package payment

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
)

// SignatureHeader carries the proof that a callback comes from the provider.
// Without it, anything on this machine could declare a payment approved.
const SignatureHeader = "X-Provider-Signature"

// Sign authenticates the exact bytes of a callback with a shared secret.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

var (
	ErrBadSignature = errors.New("the callback is not signed by the provider")
	ErrBadCallback  = errors.New("the callback makes no sense")
)

// ReadCallback checks the signature before it looks at the content.
func ReadCallback(secret, signature string, body []byte) (Result, error) {
	var r Result
	if secret == "" || !hmac.Equal([]byte(Sign(secret, body)), []byte(signature)) {
		return r, ErrBadSignature
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return r, ErrBadCallback
	}
	status := http.StatusOK
	if r.Status == Pending {
		status = http.StatusAccepted
	}
	if r.RunID == "" || r.OperationKey == "" || r.check(r.RunID, r.OperationKey, r.Kind, status) != nil {
		return r, ErrBadCallback
	}
	return r, nil
}
