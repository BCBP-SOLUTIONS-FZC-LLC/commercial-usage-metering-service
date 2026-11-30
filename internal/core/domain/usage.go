package domain

// Resource is a metered resource (LLD §4.1).
type Resource string

// Resources.
const (
	ResourceLLMTokens   Resource = "llm_tokens"
	ResourceAPIRequests Resource = "api_requests"
)

// Payer says who a call counts against (CD-40). Platform calls never count
// against a tenant (USG-INV-4).
type Payer string

// Payers.
const (
	PayerTenant   Payer = "tenant"
	PayerPlatform Payer = "platform"
)
