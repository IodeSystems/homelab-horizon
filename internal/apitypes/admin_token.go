package apitypes

// AdminTokenRotatePath replaces the shared admin token (POST).
const AdminTokenRotatePath = "/api/v1/admin-token/rotate"

// AdminTokenRotateRequest: the signed-in admin's current authenticator code.
// Rotation is refused to the shared token itself: whoever holds a leaked token
// must not be able to lock its owner out by rotating it.
type AdminTokenRotateRequest struct {
	Code string `json:"code"`
}

// AdminTokenRotateResp carries the new token ONCE; hz keeps it only in its
// token file. Update lists what still holds the old one.
type AdminTokenRotateResp struct {
	Token     string   `json:"token"`
	TokenFile string   `json:"tokenFile"`
	Disabled  bool     `json:"disabled"`
	Update    []string `json:"update"`
}

// ServiceTokenRotatePath: an admin rolls a service's token (POST). The
// response is a TokenRollResponse.
const ServiceTokenRotatePath = "/api/v1/services/token/rotate"

// ServiceTokenRotateRequest names the service whose token is replaced.
type ServiceTokenRotateRequest struct {
	Name string `json:"name"`
}
