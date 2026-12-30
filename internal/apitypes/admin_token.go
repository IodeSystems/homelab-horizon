package apitypes

// AdminTokenRotatePath replaces the shared admin token (POST).
const AdminTokenRotatePath = "/api/v1/admin-token/rotate"

// AdminTokenRotateRequest: the signed-in admin's current authenticator code.
// The shared token itself sends none, and may rotate itself only from inside
// its network lock (AdminTokenNetsPath); with no lock it is refused, so that
// whoever holds a leaked copy cannot lock its owner out by rotating it.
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

// AdminTokenNetsPath reads (GET) or sets (POST) the shared admin token's
// network lock.
const AdminTokenNetsPath = "/api/v1/admin-token/networks"

// AdminTokenNetsRequest sets the lock: CIDRs or bare addresses, and the
// signed-in admin's current code. An empty Nets clears the lock.
type AdminTokenNetsRequest struct {
	Nets []string `json:"nets"`
	Code string   `json:"code"`
}

// AdminTokenNetsResp is the lock in force. Error is set when the stored lock
// does not parse, which refuses the token everywhere. SelfRotate: the token may
// rotate itself, from inside the lock.
type AdminTokenNetsResp struct {
	Nets       []string `json:"nets"`
	Error      string   `json:"error,omitempty"`
	SelfRotate bool     `json:"selfRotate"`
}
