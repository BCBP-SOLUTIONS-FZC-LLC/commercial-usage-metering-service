// Package main global Swagger annotations. `swag init` reads this file (via
// `-g swagger_info.go`) for the top-level OpenAPI document; per-handler
// annotations live next to each handler under internal/adapter/inbound/http/.
//
// Regenerate with `make swag`. docs/swagger/ is checked in; `make swag-check`
// fails a PR whose annotations diverge from it.
//
// @title          Commercial Usage & Metering Service
// @version        1.0
// @description    Counts each tenant's metered consumption, raises quota events, propagates Entitlements' limits to the enforcement points, closes monthly periods and reports add-on consumption (LLD §2).
// @description
// @description    **Route prefixes.** `/api/v1/tenants/*` through the ingress (tenant admin UI). `/api/v1/internal/*` mesh-only, admitted by mTLS principal. `/api/v1/operator/*` `platform_operator` only.
// @description
// @description    **Never enforces.** No route refuses a tenant's call; enforcement is the Gateway's and the ingress's (USG-INV-1).
//
// @contact.name   BCBP Solutions Commercial Team
//
// @license.name   Proprietary
//
// @host      localhost:8080
// @BasePath  /
//
// @securityDefinitions.apikey TenantID
// @in                         header
// @name                       x-tenant-id
// @description                Tenant UUID injected by the gateway. Sets the RLS scope.
//
// @securityDefinitions.apikey UserID
// @in                         header
// @name                       x-user-id
// @description                Authenticated user (or operator) UUID injected by the gateway.
//
// @securityDefinitions.apikey TenantRoles
// @in                         header
// @name                       x-tenant-roles
// @description                Comma-separated roles. Operator routes require `platform_operator`.
package main
