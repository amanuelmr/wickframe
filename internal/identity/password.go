// SPDX-License-Identifier: AGPL-3.0-only

package identity

import (
	"fmt"
	"unicode/utf8"
)

// Password lengths, in characters (ADR-0014).
const (
	MinPassword = 12
	MaxPassword = 128
)

// validPassword returns a ValidationError on field for a password of the wrong
// length.
func validPassword(field, password string) error {
	if n := utf8.RuneCountInString(password); n < MinPassword || n > MaxPassword {
		return &ValidationError{Field: field, Message: fmt.Sprintf("must be %d to %d characters", MinPassword, MaxPassword)}
	}
	return nil
}
