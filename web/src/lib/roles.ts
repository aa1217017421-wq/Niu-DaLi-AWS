/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { t } from 'i18next'

export const ROLE = {
  GUEST: 0, // 后续如果需要用到这个角色那就再加，同语先留一下
  USER: 1,
  // Delegated user managers: manage only the users they created.
  USER_MANAGER: 5,
  THIRD_LEVEL_USER: 6,
  // Read-only site viewer: site-wide usage with upstream details redacted.
  // Upstream uses 5, which this deployment already stores for USER_MANAGER;
  // the value must match common.RoleViewerUser on the server.
  VIEWER: 7,
  ADMIN: 10,
  SUPER_ADMIN: 100,
} as const

export type RoleValue = (typeof ROLE)[keyof typeof ROLE]

/**
 * Administrators and the delegated user managers can open user management.
 * The read-only viewer sits numerically above the delegated roles but holds
 * no management permission, so a plain `role >= USER_MANAGER` check is wrong.
 */
export function canAccessUserManagement(role?: number): boolean {
  return (
    (role ?? ROLE.GUEST) >= ROLE.ADMIN ||
    role === ROLE.USER_MANAGER ||
    role === ROLE.THIRD_LEVEL_USER
  )
}

const DEFAULT_ROLE = ROLE.GUEST

const ROLE_LABEL_KEYS: Record<RoleValue, string> = {
  [ROLE.SUPER_ADMIN]: 'Super Admin',
  [ROLE.ADMIN]: 'Admin',
  [ROLE.VIEWER]: 'Read-only Admin',
  [ROLE.USER]: 'User',
  [ROLE.USER_MANAGER]: 'User Manager',
  [ROLE.THIRD_LEVEL_USER]: 'Third-level User',
  [ROLE.GUEST]: 'Guest',
}

export function getRoleLabelKey(role?: number): string {
  return ROLE_LABEL_KEYS[role as RoleValue] ?? ROLE_LABEL_KEYS[DEFAULT_ROLE]
}

export function getRoleLabel(role?: number): string {
  return t(getRoleLabelKey(role))
}
