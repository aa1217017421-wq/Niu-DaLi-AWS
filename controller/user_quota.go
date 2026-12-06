package controller

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func manageUserQuota(c *gin.Context, req ManageRequest) {
	action := "generic"
	params := model.AuditFields{
		"target_user_id":  req.Id,
		"mode":            req.Mode,
		"requested_quota": req.Value,
	}
	switch req.Mode {
	case "add":
		action = "user.quota_add"
	case "subtract":
		action = "user.quota_subtract"
	case "override":
		action = "user.quota_override"
	default:
		params["action"] = "add_quota"
		params["method"] = c.Request.Method
		params["route"] = c.FullPath()
	}
	success := false
	defer func() {
		content := auditContentEN(action, params)
		if !success {
			// Failed requests have no committed balance changes to render.
			content = "Failed user quota adjustment"
		}
		model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), content, c.ClientIP(), action, params,
			auditOperatorInfo(c), &model.AuditRequestInfo{
				Method: c.Request.Method, Route: c.FullPath(), Status: c.Writer.Status(), Success: success,
			}, c)
		markAuditLogged(c)
	}()

	var adjustment *model.UserQuotaAdjustment
	var err error
	if common.IsDelegatedUserManager(c.GetInt("role")) {
		adjustment, err = model.TransferManagedUserQuota(req.Id, c.GetInt("id"), c.GetInt("role"), req.Mode, req.Value)
	} else {
		adjustment, err = model.AdjustUserQuota(req.Id, c.GetInt("role"), req.Mode, req.Value)
	}
	if err != nil {
		switch {
		case errors.Is(err, model.ErrInvalidUserQuotaAdjustment):
			params["failure_reason"] = "invalid_parameters"
			if (req.Mode == "add" || req.Mode == "subtract") && req.Value <= 0 {
				common.ApiErrorT(c, "Quota change amount cannot be zero")
			} else {
				common.ApiErrorT(c, "Invalid parameters")
			}
		case errors.Is(err, model.ErrUserQuotaPermission):
			params["failure_reason"] = "permission_denied"
			common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		case errors.Is(err, gorm.ErrRecordNotFound) && common.IsDelegatedUserManager(c.GetInt("role")):
			params["failure_reason"] = "permission_denied"
			common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		case errors.Is(err, gorm.ErrRecordNotFound):
			params["failure_reason"] = "target_not_found"
			common.ApiErrorT(c, "User does not exist")
		case errors.Is(err, model.ErrWalletQuotaLimitExceeded):
			params["failure_reason"] = "quota_limit_exceeded"
			common.ApiError(c, err)
		case errors.Is(err, model.ErrQuotaTransferInsufficient):
			params["failure_reason"] = "insufficient_quota"
			common.ApiErrorT(c, "Insufficient quota")
		case errors.Is(err, model.ErrQuotaTransferUnavailable):
			params["failure_reason"] = "transfer_unavailable"
			common.ApiErrorT(c, "Quota transfers are temporarily unavailable; retry after accounting has synchronized")
		default:
			params["failure_reason"] = "database_error"
			common.ApiError(c, err)
		}
		return
	}

	params["target_username"] = adjustment.Username
	params["from"] = adjustment.Before
	params["to"] = adjustment.After
	if adjustment.OperatorID != 0 {
		params["manager_user_id"] = adjustment.OperatorID
		params["manager_from"] = adjustment.OperatorBefore
		params["manager_to"] = adjustment.OperatorAfter
	}
	if req.Mode != "override" {
		params["quota"] = req.Value
	}
	success = true
	operation := model.AuditOperation{Action: action, Params: params}
	model.RecordLogWithAdminInfo(adjustment.UserID, model.LogTypeTopup,
		auditContentEN(action, params), auditOperatorInfo(c), &operation, c)
	if adjustment.OperatorID != 0 && adjustment.OperatorBefore != adjustment.OperatorAfter {
		model.RecordLogWithAdminInfo(adjustment.OperatorID, model.LogTypeTopup,
			fmt.Sprintf("Managed user quota transfer: user %d, balance %d -> %d", adjustment.UserID, adjustment.OperatorBefore, adjustment.OperatorAfter), auditOperatorInfo(c), &operation, c)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}
