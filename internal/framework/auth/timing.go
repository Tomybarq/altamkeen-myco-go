package auth

import "sync"

// dummyHash is a real argon2id hash with the current parameters, computed
// once, so BurnPasswordCheck costs exactly what a wrong password costs.
var dummyHash = sync.OnceValue(func() string {
	h, err := HashPassword("myco-login-timing-equaliser")
	if err != nil {
		return ""
	}
	return h
})

// BurnPasswordCheck runs one argon2id verification against a fixed hash and
// discards the result. Call it on every failed lookup path (unknown email,
// unknown association code) so a failed login takes as long as a wrong
// password and response timing does not reveal which accounts exist.
func BurnPasswordCheck(password string) {
	if h := dummyHash(); h != "" {
		_, _ = VerifyPassword(h, password)
	}
}
