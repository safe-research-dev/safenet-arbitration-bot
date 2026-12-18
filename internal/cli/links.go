package cli

import (
	"cmp"
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/erc20"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/executions"
	"github.com/safe-research/safenet-arbitration-bot/internal/links"
	"github.com/safe-research/safenet-arbitration-bot/internal/native"
)

// linksReport is the JSON output of `arbot links`.
type linksReport struct {
	ChainID uint64 `json:"chainId"`
	// SafeBlock is the request's Safe block.
	SafeBlock uint64         `json:"safeBlock"`
	Safe      ethrpc.Address `json:"safe"`
	Address   ethrpc.Address `json:"address"`
	// Range is the blocks that the transfers were read in.
	Range linksRange `json:"range"`
	// History is how the executions were found, as in `arbot executions -all`.
	History linksHistory `json:"history"`
	// TransfersOut are the ERC-20 transfers from the Safe to the address, and
	// TransfersIn those from the address to the Safe, with its native currency that
	// the Safe logged, both in the order of their logs.
	TransfersOut []transfer `json:"transfersOut"`
	TransfersIn  []transfer `json:"transfersIn"`
	// Executions are the executions of the Safe, up to the Safe block, whose Safe
	// transaction names the address.
	Executions []linkedExecution `json:"executions"`
	// Unchecked are the executions whose Safe transaction no source has, so that
	// none is known to name the address or not.
	Unchecked []uncheckedExecution `json:"unchecked"`
	// Transactions are the transactions of the range whose logs were searched for
	// the address: the creation of the Safe, its executions, and every ERC-20 and
	// native transfer into it, whoever sent it. It is empty if Search says that
	// they weren't read.
	Transactions []links.Transaction `json:"transactions"`
	Search       linksSearch         `json:"search"`
}

// linksSearch is whether `arbot links` read the receipts of the transactions of
// the range.
type linksSearch struct {
	// Read is false if there are more than Cap transactions, so that none were
	// read, and the rest of the output stands.
	Read bool `json:"read"`
	// Count is the number of transactions to read, and Cap the most that it reads.
	Count int `json:"count"`
	Cap   int `json:"cap"`
	// Creation is whether the creation transaction is among them: it isn't if it is
	// unknown, or before the range.
	Creation bool `json:"creation"`
}

// maxLinkTransactions is the most transactions that `arbot links` reads the
// receipts of. Above it, it reports that it didn't read any, rather than some.
const maxLinkTransactions = 1000

// linksRange is a range of blocks, including both ends. FromCreation is whether
// it starts at the block that created the Safe's account. It doesn't say that
// the range holds everything that reached the address: transfers to the Safe's
// address before it had code are in earlier blocks.
type linksRange struct {
	FromBlock    uint64 `json:"fromBlock"`
	ToBlock      uint64 `json:"toBlock"`
	FromCreation bool   `json:"fromCreation"`
}

// linksHistory is how `arbot links` found the executions of the Safe.
type linksHistory struct {
	Service  serviceSource           `json:"service"`
	Nonce    *big.Int                `json:"nonce"`
	Complete bool                    `json:"complete"`
	Missing  []executions.NonceRange `json:"missingNonces"`
	Creation *executions.Creation    `json:"creation"`
}

// linkedExecution is an execution whose Safe transaction names the address.
type linkedExecution struct {
	Nonce      *big.Int    `json:"nonce"`
	SafeTxHash ethrpc.Hash `json:"safeTxHash"`
	TxHash     ethrpc.Hash `json:"txHash"`
	Block      uint64      `json:"block"`
	BlockTime  time.Time   `json:"blockTime"`
	// Success is whether the Safe transaction's call succeeded. A failed one
	// reverted its call, though it used its nonce and may have paid a refund.
	Success bool `json:"success"`
	// Proposal is whether the Safe transaction is the request's own, whose
	// execution before the proposal is onchain data (§ 2.8). It is left out if it
	// isn't.
	Proposal bool           `json:"proposal,omitempty"`
	To       ethrpc.Address `json:"to"`
	// Fields are the fields of the Safe transaction that name the address, as
	// links.Fields has them.
	Fields []string `json:"fields"`
}

// uncheckedExecution is an execution with no known Safe transaction.
type uncheckedExecution struct {
	SafeTxHash ethrpc.Hash `json:"safeTxHash"`
	TxHash     ethrpc.Hash `json:"txHash"`
	Block      uint64      `json:"block"`
}

// linksCommand lists the links between the Safe of a request and an address
// before the proposal.
func linksCommand(ctx context.Context, e *env, args []string) error {
	flags := e.flagSet("links")
	asJSON := flags.Bool("json", false, "write the links as JSON")
	requestFile := flags.String("request-file", "", "read the Safe, its chain, and the block from the request in the JSON file at `path`, as written by arbot info -json")
	blocks := flags.Uint64("blocks", defaultScanBlocks, "scan this number of blocks up to the request's Safe block for transfers, but not before the Safe's creation")
	flags.Usage = func() {
		out := flags.Output()
		fmt.Fprintf(out, "Usage: %s links [flags] -request-file <path> <address>\n\n", e.progname)
		fmt.Fprintf(out, "Lists what the Safe of a request and an address, such as a recipient, have to do with each other, from\n")
		fmt.Fprintf(out, "the Safe's chain, as of the request's Safe block, without anything later:\n\n")
		fmt.Fprintf(out, "  transfersOut  the ERC-20 Transfer events from the Safe to the address\n")
		fmt.Fprintf(out, "  transfersIn   the ERC-20 Transfer events from the address to the Safe, and the native currency that the\n")
		fmt.Fprintf(out, "                address sent to it, which the Safe's SafeReceived events show\n")
		fmt.Fprintf(out, "  executions    the executions of the Safe whose Safe transaction names the address: as its target, or\n")
		fmt.Fprintf(out, "                its refund receiver or gas token, or with its 20 bytes anywhere in its data, such as in a\n")
		fmt.Fprintf(out, "                padded argument or a packed MultiSend transaction\n\n")
		fmt.Fprintf(out, "The transfers are read from the logs in the last -blocks blocks up to the Safe block (default %d, as\n", defaultScanBlocks)
		fmt.Fprintf(out, "arbot transfers does), but not before the Safe's creation, which is found as arbot executions -all finds\n")
		fmt.Fprintf(out, "it, with the Safe Transaction Service, an offchain source that the output reports. A larger -blocks\n")
		fmt.Fprintf(out, "reads further back. The output has the range, and whether it starts at the creation: a transfer\n")
		fmt.Fprintf(out, "before it isn't listed, and neither is what was sent to the Safe's address before it had code in an earlier block, so\n")
		fmt.Fprintf(out, "none listed is \"none in the range\", not \"never\". The Transfer events show\n")
		fmt.Fprintf(out, "that a token logged a transfer, not why: any contract can log one, so name the token. Native currency\n")
		fmt.Fprintf(out, "sent out of the Safe, ERC-721 transfers, and native currency that reached the Safe without a\n")
		fmt.Fprintf(out, "SafeReceived event aren't listed.\n\n")
		fmt.Fprintf(out, "The executions are all those that arbot executions -all finds up to the Safe block, with its history:\n")
		fmt.Fprintf(out, "the Safe's nonce, whether the executions use every nonce below it, and the nonces that they don't.\n")
		fmt.Fprintf(out, "Executions by modules aren't listed. An execution whose Safe transaction no source has is listed as\n")
		fmt.Fprintf(out, "unchecked: it may name the address.\n\n")
		fmt.Fprintf(out, "It also reads the receipts of the transactions in the range: the one that created the Safe, if it is\n")
		fmt.Fprintf(out, "known, those of its executions, and those of every transfer into the Safe, from any sender, since the\n")
		fmt.Fprintf(out, "one that funded it may not be the address. For each, it reports its roles, sender, and target, and the\n")
		fmt.Fprintf(out, "logs that name the address: emitted by it, or with its 20 bytes in a topic or the data, with the name of\n")
		fmt.Fprintf(out, "the well-known event that the log is, if it is one, as arbot events decodes it. Any contract can emit a\n")
		fmt.Fprintf(out, "log with the signature of a well-known event, so check the emitter. It doesn't read the receipts of\n")
		fmt.Fprintf(out, "executions by modules, which don't use a nonce, of ERC-721 transfers into the Safe, or of native currency\n")
		fmt.Fprintf(out, "that reached it without a SafeReceived event, so a log of those isn't searched. If there are more than\n")
		fmt.Fprintf(out, "%d transactions to read, it reads none, and says so in the search: read the ones that matter with\n", maxLinkTransactions)
		fmt.Fprintf(out, "arbot events, or use -blocks for a shorter range.\n\n")
		flags.PrintDefaults()
	}
	if err := parse(flags, args, 1); err != nil {
		return err
	}
	address, err := ethrpc.ParseAddress(flags.Arg(0))
	if err != nil {
		return usageError(fmt.Sprintf("address %q: %v", flags.Arg(0), err))
	}
	if *blocks == 0 {
		return usageError("-blocks must be at least 1")
	}
	ref, err := openSafe(ctx, e, *requestFile)
	if err != nil {
		return err
	}
	finder := &executions.Finder{
		Eth:     ref.eth,
		Service: txService(e, ref.ChainID),
		Warn:    func(err error) { fmt.Fprintf(e.stderr, "%s: warning: %v\n", e.progname, err) },
	}
	if finder.Service == nil {
		return errNoTxService("links", ref.ChainID)
	}
	observed := time.Now().UTC().Truncate(time.Second)
	history, err := finder.FindAll(ctx, ref.Safe, ethrpc.BlockNumber(ref.SafeBlock))
	if err != nil {
		return err
	}
	report := linksReport{
		ChainID: ref.ChainID, SafeBlock: ref.SafeBlock, Safe: ref.Safe, Address: address,
		History: linksHistory{
			Service: serviceSource{URL: finder.Service.URL(), ObservedAt: observed},
			Nonce:   history.Nonce, Complete: history.Complete(), Missing: history.Missing, Creation: history.Creation,
		},
		TransfersOut: []transfer{}, TransfersIn: []transfer{}, Executions: []linkedExecution{}, Unchecked: []uncheckedExecution{},
		Transactions: []links.Transaction{},
	}
	report.Range = linksBlocks(history.Creation, ref.SafeBlock, *blocks)
	if !report.Range.FromCreation {
		finder.Warn(fmt.Errorf("the transfers are read from block %d, not from the creation of the Safe, so those before it aren't listed", report.Range.FromBlock))
	}

	from, to := ethrpc.BlockNumber(report.Range.FromBlock), ethrpc.BlockNumber(report.Range.ToBlock)
	out, err := erc20.TransfersFrom(ctx, ref.eth, ref.Safe, &address, from, to)
	if err != nil {
		return err
	}
	report.TransfersOut = append(report.TransfersOut, tokenTransfers(out)...)
	in, err := erc20.TransfersTo(ctx, ref.eth, ref.Safe, &address, from, to)
	if err != nil {
		return err
	}
	received, err := native.ReceivedBy(ctx, ref.eth, ref.Safe, &address, from, to)
	if err != nil {
		return err
	}
	report.TransfersIn = append(append(report.TransfersIn, tokenTransfers(in)...), nativeTransfers(received)...)
	for _, list := range [][]transfer{report.TransfersOut, report.TransfersIn} {
		slices.SortStableFunc(list, func(a, b transfer) int {
			return cmp.Or(cmp.Compare(a.Block, b.Block), cmp.Compare(a.LogIndex, b.LogIndex))
		})
		// The client reads each block's header once, for all of its transfers.
		for i := range list {
			if list[i].BlockTime, err = ref.eth.BlockTime(ctx, ethrpc.BlockNumber(list[i].Block)); err != nil {
				return fmt.Errorf("reading the time of block %d: %w", list[i].Block, err)
			}
		}
	}

	for _, x := range history.Executions {
		if x.Transaction == nil {
			report.Unchecked = append(report.Unchecked, uncheckedExecution{SafeTxHash: x.SafeTxHash, TxHash: x.TxHash, Block: x.Block})
			continue
		}
		fields := links.Fields(x.Transaction, address)
		if fields == nil {
			continue
		}
		blockTime, err := ref.eth.BlockTime(ctx, ethrpc.BlockNumber(x.Block))
		if err != nil {
			return fmt.Errorf("reading the time of block %d: %w", x.Block, err)
		}
		report.Executions = append(report.Executions, linkedExecution{
			Nonce: x.Transaction.Nonce, SafeTxHash: x.SafeTxHash, TxHash: x.TxHash, Block: x.Block, BlockTime: blockTime,
			Success: x.Success, Proposal: x.SafeTxHash == ref.SafeTxHash, To: x.Transaction.To, Fields: fields,
		})
	}
	if c := report.History.Creation; c != nil {
		if c.BlockTime, err = ref.eth.BlockTime(ctx, ethrpc.BlockNumber(c.Block)); err != nil {
			return fmt.Errorf("reading the time of block %d, where the Safe's account was created: %w", c.Block, err)
		}
	}
	// FindAll warns about anything else that leaves the history incomplete.
	if len(history.Missing) > 0 {
		finder.Warn(fmt.Errorf("the executions found don't account for every nonce below the Safe's nonce %s at block %d", history.Nonce, ref.SafeBlock))
	}

	// The transactions of the range: the creation, the executions, and the inflows
	// from any sender, since the one that funded the Safe may not be the address.
	candidates := map[ethrpc.Hash]*links.Candidate{}
	// add notes that the transaction has the role, found in the logs, if any.
	var rangeErr error
	add := func(hash ethrpc.Hash, role string, block uint64, logs ...ethrpc.Log) *links.Candidate {
		// A log outside the requested range is a node's invalid answer to the scan.
		for _, l := range logs {
			if l.BlockNumber < ethrpc.BlockNumber(report.Range.FromBlock) || l.BlockNumber > ethrpc.BlockNumber(report.Range.ToBlock) {
				rangeErr = cmp.Or(rangeErr, ethrpc.InvalidResponse(fmt.Errorf("the node returned a log of transaction %s in block %d, outside the blocks %d to %d that were read", hash, l.BlockNumber, report.Range.FromBlock, report.Range.ToBlock)))
			}
		}
		c := candidates[hash]
		if c == nil {
			c = &links.Candidate{Block: block}
			candidates[hash] = c
		}
		if !slices.Contains(c.Roles, role) {
			c.Roles = append(c.Roles, role)
		}
		c.Logs = append(c.Logs, logs...)
		return c
	}
	if c := history.Creation; c != nil && c.TxHash != nil && c.Block >= report.Range.FromBlock {
		add(*c.TxHash, links.RoleCreation, c.Block)
	}
	for _, x := range history.Executions {
		if x.Block >= report.Range.FromBlock {
			c := add(x.TxHash, links.RoleExecution, x.Block, x.Log)
			// A transaction can execute several Safe transactions.
			c.Proposal = c.Proposal || x.SafeTxHash == ref.SafeTxHash
		}
	}
	anyIn, err := erc20.TransfersTo(ctx, ref.eth, ref.Safe, nil, from, to)
	if err != nil {
		return err
	}
	anyReceived, err := native.ReceivedBy(ctx, ref.eth, ref.Safe, nil, from, to)
	if err != nil {
		return err
	}
	for _, t := range anyIn {
		add(t.TxHash, links.RoleInflow, t.Block, t.Log)
	}
	for _, t := range anyReceived {
		add(t.TxHash, links.RoleInflow, t.Block, t.Log)
	}
	if rangeErr != nil {
		return rangeErr
	}
	report.Search = linksSearch{Read: len(candidates) <= maxLinkTransactions, Count: len(candidates), Cap: maxLinkTransactions}
	if c := history.Creation; c != nil && c.TxHash != nil {
		report.Search.Creation = candidates[*c.TxHash] != nil
	}
	if report.Search.Read {
		if report.Transactions, err = links.Search(ctx, ref.eth, address, ref.SafeBlock, candidates); err != nil {
			return err
		}
	} else {
		finder.Warn(fmt.Errorf("the Safe has %d transactions in blocks %d to %d, more than the %d that links reads the logs of, so it read none: read the ones that matter with %s events", len(candidates), from, to, maxLinkTransactions, e.progname))
	}

	if *asJSON {
		return writeJSON(e.stdout, report)
	}
	return report.write(e)
}

// linksBlocks returns the range of the transfers: the last blocks blocks up to
// the Safe block, but not before the block that created the Safe's account, if
// it is known.
func linksBlocks(creation *executions.Creation, safeBlock, blocks uint64) linksRange {
	r := linksRange{FromBlock: safeBlock - min(blocks-1, safeBlock), ToBlock: safeBlock}
	if creation != nil && creation.Block >= r.FromBlock {
		r.FromBlock = creation.Block
	}
	r.FromCreation = creation != nil && r.FromBlock == creation.Block
	return r
}

// write writes the text output of `arbot links`.
func (r *linksReport) write(e *env) error {
	h := r.History
	fmt.Fprintf(e.stdout, "Links between %s and %s on chain %d, up to block %d\n\n", r.Safe, r.Address, r.ChainID, r.SafeBlock)
	fmt.Fprintf(e.stdout, "Transfers read in blocks %d to %d", r.Range.FromBlock, r.Range.ToBlock)
	if r.Range.FromCreation {
		fmt.Fprintf(e.stdout, ", from the creation of the Safe (it excludes the earlier blocks, where transfers to its address before it had code are, but includes the creation block, which can have transfers from before the deployment)\n")
	} else {
		fmt.Fprintf(e.stdout, ", not from the creation of the Safe: earlier ones aren't listed\n")
	}
	completeness := "complete"
	if !h.Complete {
		completeness = "incomplete"
	}
	fmt.Fprintf(e.stdout, "Executions listed by the Safe Transaction Service %q, observed %s, and confirmed by the Safe's logs\n", h.Service.URL, h.Service.ObservedAt.Format(time.RFC3339))
	fmt.Fprintf(e.stdout, "Nonce at block %d: %s (%s)\n", r.SafeBlock, h.Nonce, completeness)
	if h.Missing != nil {
		fmt.Fprintf(e.stdout, "Missing nonces: %s\n", nonceRanges(h.Missing))
	}

	fmt.Fprintf(e.stdout, "\nERC-20 transfers from the Safe to the address\n\n")
	w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
	if len(r.TransfersOut) == 0 {
		fmt.Fprintln(w, "none")
	} else {
		fmt.Fprintln(w, "BLOCK\tTIME\tTRANSACTION\tTOKEN\tVALUE")
		for _, t := range r.TransfersOut {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", t.Block, t.BlockTime.Format(time.RFC3339), t.TxHash, t.Token, t.Value)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}

	fmt.Fprintf(e.stdout, "\nTransfers from the address to the Safe\n\n")
	if len(r.TransfersIn) == 0 {
		fmt.Fprintln(w, "none")
	} else {
		fmt.Fprintln(w, "BLOCK\tTIME\tTRANSACTION\tTYPE\tTOKEN\tVALUE")
		for _, t := range r.TransfersIn {
			token := "-"
			if t.Token != nil {
				token = t.Token.String()
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", t.Block, t.BlockTime.Format(time.RFC3339), t.TxHash, t.Type, token, t.Value)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}

	fmt.Fprintf(e.stdout, "\nExecutions that name the address\n\n")
	if len(r.Executions) == 0 {
		fmt.Fprintln(w, "none")
	} else {
		fmt.Fprintln(w, "NONCE\tBLOCK\tTIME\tTRANSACTION\tRESULT\tTO\tNAMES")
		for _, x := range r.Executions {
			result := "failure"
			if x.Success {
				result = "success"
			}
			if x.Proposal {
				result += ", the request's own transaction"
			}
			fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\t%s\n", x.Nonce, x.Block, x.BlockTime.Format(time.RFC3339), x.TxHash, result, x.To, strings.Join(x.Fields, ", "))
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(r.Unchecked) > 0 {
		fmt.Fprintf(e.stdout, "\n%d executions have no known Safe transaction, so they may name the address: %s\n", len(r.Unchecked), uncheckedTxs(r.Unchecked))
	}

	s := r.Search
	switch {
	case !s.Read:
		fmt.Fprintf(e.stdout, "\nTransactions not read: %d, more than the %d that links reads. Read the ones that matter with arbot events.\n", s.Count, s.Cap)
	case s.Creation:
		fmt.Fprintf(e.stdout, "\nTransactions read: the creation, the executions and the ERC-20 and native inflows in blocks %d to %d\n\n", r.Range.FromBlock, r.Range.ToBlock)
	default:
		fmt.Fprintf(e.stdout, "\nTransactions read: the executions and the ERC-20 and native inflows in blocks %d to %d. The creation transaction is unknown or before the range, so its logs weren't read.\n\n", r.Range.FromBlock, r.Range.ToBlock)
	}
	if s.Read && len(r.Transactions) == 0 {
		fmt.Fprintln(w, "none")
	} else if s.Read {
		fmt.Fprintln(w, "BLOCK\tTRANSACTION\tROLES\tFROM\tTO\tLOGS THAT NAME THE ADDRESS")
		for _, t := range r.Transactions {
			to := "-"
			if t.To != nil {
				to = t.To.String()
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d\n", t.Block, t.TxHash, roles(t), t.From, to, len(t.Logs))
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, t := range r.Transactions {
		for _, l := range t.Logs {
			event := l.Event
			if event == "" {
				event = "unknown event"
			}
			fmt.Fprintf(e.stdout, "\nLog %d of %s, emitted by %s (%s), names the address in its %s\n", l.LogIndex, t.TxHash, l.Emitter, event, strings.Join(l.Where, " and "))
		}
	}
	return nil
}

// uncheckedTxs lists the onchain transactions of unchecked executions.
func uncheckedTxs(list []uncheckedExecution) string {
	hashes := make([]string, len(list))
	for i, x := range list {
		hashes[i] = x.TxHash.String()
	}
	return strings.Join(hashes, ", ")
}

// roles returns the roles of a transaction for the text output, marking the one
// that executed the request's own Safe transaction.
func roles(t links.Transaction) string {
	s := strings.Join(t.Roles, ", ")
	if t.Proposal {
		s += " (the request's own transaction)"
	}
	return s
}
