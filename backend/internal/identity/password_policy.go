package identity

import (
	_ "embed"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/phone"
)

// Customer password policy (NIST SP 800-63B style): a length range, not the
// phone number, not a well-known password, and no composition rules.
const (
	PasswordMinChars = 8
	// PasswordMaxBytes is bcrypt's input limit. Longer passwords are refused,
	// never silently truncated.
	PasswordMaxBytes = 72
)

// The policy refusals. Messages never repeat the password.
var (
	errPasswordTooShort = httpx.NewError(http.StatusUnprocessableEntity, "password_too_short",
		"Use at least 8 characters for your password.")
	errPasswordTooLong = httpx.NewError(http.StatusUnprocessableEntity, "password_too_long",
		"That password is too long. Use at most 72 characters (fewer if it has accents or symbols).")
	errPasswordIsPhone = httpx.NewError(http.StatusUnprocessableEntity, "password_is_phone",
		"Do not use your phone number as your password.")
	errPasswordTooCommon = httpx.NewError(http.StatusUnprocessableEntity, "password_too_common",
		"That password is too common and easy to guess. Choose another one.")
)

//go:embed common_passwords.txt
var commonPasswordsText string

// commonPasswords is the embedded denylist, lower-case.
var commonPasswords = func() map[string]bool {
	m := map[string]bool{}
	for _, line := range strings.Split(commonPasswordsText, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m[line] = true
	}
	return m
}()

// checkPassword applies the policy to pw for the account whose phone is e164.
func checkPassword(pw, e164 string) error {
	switch {
	case len(pw) > PasswordMaxBytes:
		return errPasswordTooLong
	case utf8.RuneCountInString(pw) < PasswordMinChars:
		return errPasswordTooShort
	case isPhone(pw, e164):
		return errPasswordIsPhone
	case commonPasswords[strings.ToLower(pw)]:
		return errPasswordTooCommon
	}
	return nil
}

// isPhone reports whether pw is e164 written in any form (international,
// digits only, local with or without the leading 0, spaced).
func isPhone(pw, e164 string) bool {
	if e164 == "" {
		return false
	}
	if strings.TrimSpace(pw) == e164 || strings.TrimSpace(pw) == strings.TrimPrefix(e164, "+") {
		return true
	}
	n, err := phone.Normalize(pw)
	return err == nil && n == e164
}
