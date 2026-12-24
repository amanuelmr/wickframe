// SPDX-License-Identifier: AGPL-3.0-only

package password

import (
	"strings"
	"testing"
)

const pw = "correct horse battery"

func TestPasswordHashesHoldTheirParameters(t *testing.T) {
	h, err := Hash(pw, DefaultParams)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=47104,t=1,p=1$") {
		t.Errorf("hash = %q, want ADR-0014's parameters in it", h)
	}
	if ok, stale, err := Check(pw, h, DefaultParams); !ok || stale || err != nil {
		t.Errorf("Check(right) = %v, %v, %v", ok, stale, err)
	}
	if ok, _, _ := Check(pw+"x", h, DefaultParams); ok {
		t.Error("Check(wrong) = true")
	}
	if _, stale, _ := Check(pw, h, Params{Memory: 64, Time: 1, Threads: 1}); !stale {
		t.Error("a hash with other parameters is not stale")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=1,t=1,p=1$AA$AA", "$argon2id$v=18$m=1,t=1,p=1$AA$AA", "$argon2id$v=19$m=1,t=1,p=1$!!$AA", "$argon2id$v=19$m=1,t=1,p=1$AA$"} {
		if _, _, err := Check(pw, bad, Params{Memory: 64, Time: 1, Threads: 1}); err == nil {
			t.Errorf("Check(%q) has no error", bad)
		}
	}
}
