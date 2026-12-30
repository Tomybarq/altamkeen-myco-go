package views

// LoginPage is the sign-in form. Association is the association code
// (AS001); empty means a Bayt Al-Tamkeen platform operator login. The
// password is never echoed back.
type LoginPage struct {
	Association string
	Email       string
	Error       string
}
