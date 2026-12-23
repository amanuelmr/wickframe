// SPDX-License-Identifier: AGPL-3.0-only

package identity

import "github.com/amanuelmr/wickframe/internal/platform/id"

// PersonalOwner is the single implicit owner of everything in personal mode
// (03-domain-model §5); a users table seeds it when accounts arrive.
var PersonalOwner = id.ID{0x01, 0x9b, 0x00, 0x00, 0x00, 0x00, 0x70, 0x00, 0x80, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01}
