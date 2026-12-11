package creation

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/safe-research/safenet-arbitration-bot/internal/checks"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/executions"
	"github.com/safe-research/safenet-arbitration-bot/internal/functions"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
)

// derivation is a transaction that made a call that deploys the account.
type derivation struct {
	tx ethrpc.Transaction
	// caller is the account that made the call, and deployer the one whose CREATE2
	// ran it. safe is the Safe that made the call through execTransaction, if one
	// did.
	caller, deployer ethrpc.Address
	safe             *ethrpc.Address
	// helper is the account that the deploying call is to, and multiSend the
	// MultiSend that made the call in its batch, if one did.
	helper    ethrpc.Address
	multiSend *ethrpc.Address
}

// derive finds the transaction of the block, from its transactions' call data,
// that deployed account with CREATE2 through a known deployer, without a trace:
// the address commits to the deployer, salt and init code, so a call that
// derives it deployed it, if it succeeded. The calls are those of a
// transaction's own call, the call that a Safe's execTransaction makes in it,
// and the calls of a MultiSend that execTransaction delegate calls, which
// functions decodes. A transaction counts only if it succeeded, and a call made
// through execTransaction only if its recipient is a Safe of a § 2.1 version at
// the block, as arbot calls identifies one, and logged ExecutionSuccess, so
// that a contract that fakes the log doesn't bind a transaction. A call counts
// only if the helper that it is to ran: it has the code of the deterministic
// deployment proxy, or is a § 2.1 CreateCall, and a MultiSend that made it is a
// § 2.1 MultiSend, at the block and at the block before it, since a successful
// call to an address without code does nothing. The address proves the
// deployer, the salt and the init code, and the receipt checks bind the
// transaction. It returns nil and the reason if there isn't exactly one such
// transaction. It reads the receipts of the transactions with a matching call
// only.
//
// It doesn't check the hash of the Safe transaction, which needs the Safe's
// nonce at the block, and it doesn't expand a MultiSend in a MultiSend, so a
// creation that way has no derived transaction.
func derive(ctx context.Context, eth *ethrpc.Client, account ethrpc.Address, block ethrpc.BlockNumber, txs []ethrpc.Transaction) (*derivation, string, error) {
	none := fmt.Sprintf("the call data of the transactions of block %d has no call that deploys the account with CREATE2 through a known deployer", block)
	var found []derivation
	safes := map[ethrpc.Address]bool{}
	// A helper must have been there when the transaction ran, so it must have its
	// code at the block before too: the code at the end of the block may come from
	// an earlier transaction of the block.
	readers := []*checks.CallReader{checks.NewCallReader(eth, ethrpc.Address{}, block-1), checks.NewCallReader(eth, ethrpc.Address{}, block)}
	var unverified string
	for _, tx := range txs {
		if tx.To == nil {
			continue
		}
		for _, c := range deploys(tx, account) {
			if c.safe != nil {
				if _, ok := safes[*c.safe]; !ok {
					a, err := checks.NewCallReader(eth, *c.safe, block).Safe(ctx)
					if err != nil {
						return nil, "", fmt.Errorf("reading the Safe %s at block %d: %w", *c.safe, block, err)
					}
					safes[*c.safe] = a.Identified()
				}
				if !safes[*c.safe] {
					unverified = fmt.Sprintf("the call of transaction %s is to %s, which isn't a Safe of a § 2.1 version at block %d", tx.Hash, *c.safe, block)
					break
				}
			}
			ran := true
			var err error
			for _, reader := range readers {
				if ran, err = reader.Create2Helper(ctx, c.helper); err != nil || !ran {
					break
				}
				if c.multiSend != nil {
					var a checks.Account
					a, err = reader.Account(ctx, *c.multiSend)
					if ran = a.Contract != nil && strings.HasPrefix(a.Contract.Name, "MultiSend"); err != nil || !ran {
						break
					}
				}
			}
			if err != nil {
				return nil, "", fmt.Errorf("reading the code of the contracts that transaction %s calls at block %d: %w", tx.Hash, block, err)
			}
			if !ran {
				unverified = fmt.Sprintf("the call of transaction %s is to %s, which didn't have the code of a CREATE2 deployer or a § 2.1 CreateCall (or its MultiSend wasn't one) at blocks %d and %d", tx.Hash, c.helper, block-1, block)
				break
			}
			receipt, err := eth.GetTransactionReceipt(ctx, tx.Hash)
			if err != nil {
				return nil, "", fmt.Errorf("reading the receipt of transaction %s: %w", tx.Hash, err)
			}
			// A receipt of another transaction or block would bind the account to it.
			if receipt.TransactionHash != tx.Hash || receipt.BlockNumber != block {
				return nil, "", ethrpc.InvalidResponse(fmt.Errorf("the node returned a receipt that isn't that of transaction %s in block %d", tx.Hash, block))
			}
			// The proof that a Safe's call succeeded is a log of its receipt.
			if c.safe != nil && receipt.Logs == nil {
				return nil, "", ethrpc.InvalidResponse(fmt.Errorf("the node returned the receipt of transaction %s without a logs array", tx.Hash))
			}
			if receipt.Status == 1 && (c.safe == nil || loggedSuccess(receipt.Logs, *c.safe)) {
				found = append(found, c)
			}
			// One transaction can make the same call twice, and the second fails.
			break
		}
	}
	switch len(found) {
	case 0:
		if unverified != "" {
			return nil, unverified, nil
		}
		return nil, none, nil
	case 1:
		return &found[0], "", nil
	}
	return nil, fmt.Sprintf("the call data of %d transactions of block %d has a call that deploys the account with CREATE2, so none is bound to it", len(found), block), nil
}

// loggedSuccess reports whether logs has the ExecutionSuccess of safe.
func loggedSuccess(logs []ethrpc.Log, safe ethrpc.Address) bool {
	for _, l := range logs {
		if l.Address == safe && len(l.Topics) > 0 && l.Topics[0] == executions.ExecutionSuccessEvent {
			return true
		}
	}
	return false
}

// deploys returns the calls of tx that derive account as a CREATE2 deployment.
func deploys(tx ethrpc.Transaction, account ethrpc.Address) []derivation {
	var found []derivation
	try := func(caller, to ethrpc.Address, operation safenet.Operation, value *big.Int, data []byte, safe, multiSend *ethrpc.Address) {
		if c := checks.Create2By(caller, to, operation, value, data); c != nil && c.Address == account {
			found = append(found, derivation{tx: tx, caller: caller, deployer: c.Deployer, safe: safe, helper: to, multiSend: multiSend})
		}
	}
	value := new(big.Int)
	if tx.Value != nil {
		value = (*big.Int)(tx.Value)
	}
	try(tx.From, *tx.To, safenet.OperationCall, value, tx.Input, nil, nil)

	// A Safe makes the call of its execTransaction, if its call succeeds.
	exec := functions.Decode(tx.Input)
	if exec == nil || exec.Name != "execTransaction" {
		return found
	}
	safe := *tx.To
	to, value, data, operation := exec.Args[0].Value.(ethrpc.Address), exec.Args[1].Value.(*big.Int), exec.Args[2].Value.(ethrpc.Bytes), exec.Args[3].Value.(uint64)
	if operation > uint64(safenet.OperationDelegateCall) {
		return found
	}
	op := safenet.Operation(operation)
	try(safe, to, op, value, data, &safe, nil)

	// A MultiSend that it delegate calls makes the calls of its batch from the
	// Safe. MultiSendCallOnly makes only calls.
	batch := exec.Args[2].Call
	if op != safenet.OperationDelegateCall || !checks.IsMultiSend(to) || batch == nil || batch.Name != "multiSend" {
		return found
	}
	for _, t := range batch.Args[0].Batch {
		if checks.MultiSendCallOnly(to) && t.Operation != safenet.OperationCall {
			continue
		}
		try(safe, t.To, t.Operation, t.Value, t.FullData(), &safe, &to)
	}
	return found
}
