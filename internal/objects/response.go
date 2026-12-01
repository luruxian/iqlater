package objects

type ErrorResponse struct {
	Error Error `json:"error"`
}

type Error struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	// Code is an optional stable machine-readable error code, e.g. company_suspended.
	Code string `json:"code,omitempty"`
}
