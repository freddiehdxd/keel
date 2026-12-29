package cloudflare

// SetTurnstileEndpointForTest points a verifier at another verification
// address. It exists so that other packages' tests can stand in for
// Cloudflare with a local server; production code must not call it.
func SetTurnstileEndpointForTest(t *Turnstile, endpoint string) { t.endpoint = endpoint }
