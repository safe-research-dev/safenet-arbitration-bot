// Package links finds where an address appears in the history of a Safe.
package links

import (
	"bytes"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
)

// The fields of a Safe transaction that Fields reports.
const (
	FieldTo             = "to"
	FieldData           = "data"
	FieldRefundReceiver = "refundReceiver"
	FieldGasToken       = "gasToken"
)

// Fields returns the fields of the Safe transaction tx that name the address a,
// in the order above, or nil if none does.
//
// The data names a only if it has the 20 bytes of a anywhere, so it finds an
// address in a padded ABI word, in the packed transactions of a MultiSend, and
// in the data of a call nested in another. It also matches 20 bytes that merely
// look like the address, which a caller can tell from the decoded calls.
func Fields(tx *safenet.SafeTransaction, a ethrpc.Address) []string {
	var fields []string
	if tx.To == a {
		fields = append(fields, FieldTo)
	}
	if bytes.Contains(tx.Data, a[:]) {
		fields = append(fields, FieldData)
	}
	if tx.RefundReceiver == a {
		fields = append(fields, FieldRefundReceiver)
	}
	if tx.GasToken == a {
		fields = append(fields, FieldGasToken)
	}
	return fields
}
