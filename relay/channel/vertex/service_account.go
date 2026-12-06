package vertex

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/url"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/sync/singleflight"

	"fmt"
	"time"
)

// Credentials is a Vertex AI credential JSON: a service account key, or gcloud
// user credentials ("type": "authorized_user") that carry a refresh token.
type Credentials struct {
	Type           string `json:"type,omitempty"`
	ProjectID      string `json:"project_id"`
	PrivateKeyID   string `json:"private_key_id"`
	PrivateKey     string `json:"private_key"`
	ClientEmail    string `json:"client_email"`
	ClientID       string `json:"client_id"`
	ClientSecret   string `json:"client_secret,omitempty"`
	RefreshToken   string `json:"refresh_token,omitempty"`
	QuotaProjectID string `json:"quota_project_id,omitempty"`
}

// CredentialTypeAuthorizedUser marks gcloud user credentials, the file written
// by `gcloud auth application-default login`.
const CredentialTypeAuthorizedUser = "authorized_user"

// googleOAuthTokenURL is where user credentials trade their refresh token for
// an access token; tests point it at a local server.
var googleOAuthTokenURL = "https://oauth2.googleapis.com/token"

// ParseCredentials decodes one credential JSON. User credentials name their
// project in quota_project_id, which then serves as the project.
func ParseCredentials(raw string) (Credentials, error) {
	var creds Credentials
	if err := common.UnmarshalJsonStr(raw, &creds); err != nil {
		return Credentials{}, fmt.Errorf("failed to decode credentials file: %w", err)
	}
	if creds.ProjectID == "" {
		creds.ProjectID = creds.QuotaProjectID
	}
	return creds, nil
}

// ValidateUserCredentials reports what gcloud user credentials lack to refresh
// a token and address a project.
func (creds Credentials) ValidateUserCredentials() error {
	if creds.Type != CredentialTypeAuthorizedUser {
		return fmt.Errorf("SDK credentials must be gcloud user credentials with \"type\": \"authorized_user\", got %q", creds.Type)
	}
	if creds.ClientID == "" || creds.ClientSecret == "" || creds.RefreshToken == "" {
		return errors.New("SDK credentials need client_id, client_secret and refresh_token")
	}
	if creds.ProjectID == "" {
		return errors.New("SDK credentials need quota_project_id (gcloud auth application-default set-quota-project PROJECT_ID) or project_id")
	}
	return nil
}

// refreshUserAccessToken trades a gcloud refresh token for an access token. Like
// the service-account exchange it goes through the channel proxy only and
// always verifies the certificate. Errors carry Google's error code and
// description, never the credentials. Without an expires_in field the token is
// assumed to last one hour, Google's documented lifetime.
func refreshUserAccessToken(creds Credentials, proxy string) (string, time.Duration, error) {
	if err := creds.ValidateUserCredentials(); err != nil {
		return "", 0, err
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return "", 0, fmt.Errorf("new proxy http client failed: %w", err)
	}
	data := url.Values{}
	data.Set("grant_type", "refresh_token")
	data.Set("client_id", creds.ClientID)
	data.Set("client_secret", creds.ClientSecret)
	data.Set("refresh_token", creds.RefreshToken)
	resp, err := client.PostForm(googleOAuthTokenURL, data)
	if err != nil {
		return "", 0, fmt.Errorf("failed to refresh user access token: %w", err)
	}
	defer resp.Body.Close()
	var result struct {
		AccessToken      string  `json:"access_token"`
		ExpiresIn        float64 `json:"expires_in"`
		Error            string  `json:"error"`
		ErrorDescription string  `json:"error_description"`
	}
	if err := common.DecodeJson(resp.Body, &result); err != nil {
		return "", 0, fmt.Errorf("failed to decode token response (status %d): %w", resp.StatusCode, err)
	}
	if result.AccessToken == "" {
		return "", 0, fmt.Errorf("failed to refresh user access token (status %d): %s: %s", resp.StatusCode, result.Error, result.ErrorDescription)
	}
	lifetime := time.Hour
	if result.ExpiresIn > 0 {
		lifetime = time.Duration(result.ExpiresIn) * time.Second
	}
	return result.AccessToken, lifetime, nil
}

// accessTokenRefreshMargin is how long before Google's expiry a cached token
// is replaced, so a request never starts with a token about to expire.
const accessTokenRefreshMargin = 5 * time.Minute

type cachedAccessToken struct {
	token     string
	identity  string
	expiresAt time.Time
}

var (
	// accessTokens holds one entry per channel key slot (channel id, plus the
	// key index on multi-key channels).
	accessTokens       sync.Map
	accessTokenFlights singleflight.Group
	// fetchAccessToken is replaced in tests.
	fetchAccessToken = requestAccessToken
)

func getAccessToken(a *Adaptor, info *relaycommon.RelayInfo) (string, error) {
	cacheKey := fmt.Sprintf("%d", info.ChannelId)
	if info.ChannelIsMultiKey {
		cacheKey = fmt.Sprintf("%d-%d", info.ChannelId, info.ChannelMultiKeyIndex)
	}
	creds := a.AccountCredentials
	// A replaced, edited or moved key must not reuse another credential's
	// token. User credentials have no key ID, so the hash of the credential
	// JSON identifies them too.
	sum := sha256.Sum256([]byte(info.ApiKey))
	identity := creds.ClientEmail + "\x00" + creds.PrivateKeyID + "\x00" + hex.EncodeToString(sum[:])
	if token, ok := loadAccessToken(cacheKey, identity); ok {
		return token, nil
	}
	proxy := info.ChannelSetting.Proxy
	value, err, _ := accessTokenFlights.Do(cacheKey+"\x00"+identity, func() (any, error) {
		// A flight that finished just before this one may have stored a token.
		if token, ok := loadAccessToken(cacheKey, identity); ok {
			return token, nil
		}
		token, lifetime, err := fetchAccessToken(creds, proxy)
		if err != nil {
			return "", err
		}
		if lifetime > accessTokenRefreshMargin {
			accessTokens.Store(cacheKey, cachedAccessToken{
				token:     token,
				identity:  identity,
				expiresAt: time.Now().Add(lifetime - accessTokenRefreshMargin),
			})
		}
		return token, nil
	})
	if err != nil {
		return "", err
	}
	return value.(string), nil
}

func loadAccessToken(cacheKey, identity string) (string, bool) {
	value, ok := accessTokens.Load(cacheKey)
	if !ok {
		return "", false
	}
	entry := value.(cachedAccessToken)
	if entry.identity != identity || !time.Now().Before(entry.expiresAt) {
		return "", false
	}
	return entry.token, true
}

func createSignedJWT(email, privateKeyPEM string) (string, error) {

	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "-----BEGIN PRIVATE KEY-----", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "-----END PRIVATE KEY-----", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "\r", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "\n", "")
	privateKeyPEM = strings.ReplaceAll(privateKeyPEM, "\\n", "")

	block, _ := pem.Decode([]byte("-----BEGIN PRIVATE KEY-----\n" + privateKeyPEM + "\n-----END PRIVATE KEY-----"))
	if block == nil {
		return "", fmt.Errorf("failed to parse PEM block containing the private key")
	}

	privateKey, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return "", err
	}

	rsaPrivateKey, ok := privateKey.(*rsa.PrivateKey)
	if !ok {
		return "", fmt.Errorf("not an RSA private key")
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss":   email,
		"scope": "https://www.googleapis.com/auth/cloud-platform",
		"aud":   "https://www.googleapis.com/oauth2/v4/token",
		"exp":   now.Add(time.Minute * 35).Unix(),
		"iat":   now.Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	signedToken, err := token.SignedString(rsaPrivateKey)
	if err != nil {
		return "", err
	}

	return signedToken, nil
}

func AcquireAccessToken(creds Credentials, proxy string) (string, error) {
	token, _, err := requestAccessToken(creds, proxy)
	return token, err
}

// requestAccessToken fetches an access token: gcloud user credentials refresh
// their token, and a service account signs a JWT and exchanges it. It returns
// the token and how long Google says it lasts.
func requestAccessToken(creds Credentials, proxy string) (string, time.Duration, error) {
	if creds.Type == CredentialTypeAuthorizedUser {
		return refreshUserAccessToken(creds, proxy)
	}
	signedJWT, err := createSignedJWT(creds.ClientEmail, creds.PrivateKey)
	if err != nil {
		return "", 0, fmt.Errorf("failed to create signed JWT: %w", err)
	}
	token, lifetime, err := exchangeJwtForAccessToken(signedJWT, proxy)
	if err != nil {
		return "", 0, fmt.Errorf("failed to exchange JWT for access token: %w", err)
	}
	return token, lifetime, nil
}

// exchangeJwtForAccessToken trades a signed service-account JWT for an access
// token at Google's OAuth endpoint. It goes through the channel proxy only and
// always verifies the certificate; the channel's TLS setting does not apply.
// Without an expires_in field the token is assumed to last one hour, Google's
// documented lifetime.
func exchangeJwtForAccessToken(signedJWT string, proxy string) (string, time.Duration, error) {
	authURL := "https://www.googleapis.com/oauth2/v4/token"
	data := url.Values{}
	data.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	data.Set("assertion", signedJWT)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return "", 0, fmt.Errorf("new proxy http client failed: %w", err)
	}

	resp, err := client.PostForm(authURL, data)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", 0, err
	}

	accessToken, ok := result["access_token"].(string)
	if !ok {
		return "", 0, fmt.Errorf("failed to get access token: %v", result)
	}
	lifetime := time.Hour
	if seconds, ok := result["expires_in"].(float64); ok && seconds > 0 {
		lifetime = time.Duration(seconds) * time.Second
	}
	return accessToken, lifetime, nil
}
