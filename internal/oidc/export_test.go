package oidc

import "time"

// SetTimeout shortens how long v waits for its issuer.
func SetTimeout(v *Verifier, d time.Duration) { v.timeout = d }
