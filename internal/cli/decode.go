package cli

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/safe-research/safenet-arbitration-bot/internal/calldecode"
	"github.com/safe-research/safenet-arbitration-bot/internal/checks"
	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/solabi"
	"github.com/safe-research/safenet-arbitration-bot/internal/sourcify"
)

// decodeReport is the JSON output of `arbot decode`.
type decodeReport struct {
	ChainID   uint64 `json:"chainId"`
	SafeBlock uint64 `json:"safeBlock"`
	// Call is the number of the call that -call decodes, as arbot calls numbers
	// them, and is left out without -call.
	Call int `json:"call,omitempty"`
	*calldecode.Report
}

// decodeCommand decodes the data of a call on the Safe's chain of a request
// with the ABI that Sourcify verified.
func decodeCommand(ctx context.Context, e *env, args []string) error {
	flags := e.flagSet("decode")
	asJSON := flags.Bool("json", false, "write the decoded call as JSON")
	requestFile := flags.String("request-file", "", "read the Safe's chain and block from the request in the JSON file at `path`, as written by arbot info -json")
	callFlag := flags.Int("call", 0, "decode call number `N` of the Safe transaction, as arbot calls numbers them, instead of -data to an address")
	dataFlag := flags.String("data", "", "decode the call `data`, in hex, to the address that the argument gives")
	flags.Usage = func() {
		out := flags.Output()
		fmt.Fprintf(out, "Usage: %s decode [flags] -request-file <path> {-call N | -data <hex> <address>}\n\n", e.progname)
		fmt.Fprintf(out, "Decodes the data of a call to a contract on the Safe's chain of a request, as of the request's Safe\n")
		fmt.Fprintf(out, "block, with the contract's ABI that Sourcify verified, an offchain source (Charter § 3.4): the\n")
		fmt.Fprintf(out, "function that the data's selector names, and its arguments, with the names and types of the ABI. With\n")
		fmt.Fprintf(out, "-call, it decodes call N of the Safe transaction, as arbot calls lists and numbers them, and with\n")
		fmt.Fprintf(out, "-data, the data of a call to the address, such as the call data that an argument of a decoded call\n")
		fmt.Fprintf(out, "has for another contract. Like arbot signatures, it reports the URL that it fetched each ABI from and\n")
		fmt.Fprintf(out, "when, and fails unless the code that Sourcify verified is the account's code as of the Safe block.\n\n")
		fmt.Fprintf(out, "If the contract's ABI has no function with the selector, and the contract has a fallback function or\n")
		fmt.Fprintf(out, "isn't verified, it calls facetAddress(bytes4) on the contract with the selector as of the Safe block,\n")
		fmt.Fprintf(out, "the EIP-2535 function with which a diamond names the facet that it delegates a call with the selector\n")
		fmt.Fprintf(out, "to, and decodes the data with the ABI that Sourcify verified for the facet's code at the block. That\n")
		fmt.Fprintf(out, "facet is what the contract's code returns: a contract that isn't a diamond can return any address, so\n")
		fmt.Fprintf(out, "the facet only runs the call if the contract is one, which its verified source code shows. A call that\n")
		fmt.Fprintf(out, "reverts, halts, or returns the zero address or data that isn't an address names no facet. Another\n")
		fmt.Fprintf(out, "proxy, such as an EIP-1967 proxy, delegates its calls to an implementation that this doesn't look up,\n")
		fmt.Fprintf(out, "so its functions are \"no-function\": decode the data with -data to the implementation's address.\n\n")
		fmt.Fprintf(out, "The function is null, with a reason, if it is unknown: \"no-code\" for an account, or a facet, without\n")
		fmt.Fprintf(out, "code, which runs no code, \"no-selector\" for data shorter than 4 bytes, which runs the receive or\n")
		fmt.Fprintf(out, "fallback function, \"unverified\" for a contract, or a facet, that Sourcify hasn't verified, and\n")
		fmt.Fprintf(out, "\"no-function\" for a selector that the verified ABI, of the facet if there is one, has no function\n")
		fmt.Fprintf(out, "for. The arguments are decoded strictly, as Solidity's ABI decoder v2 reads them, and if they don't\n")
		fmt.Fprintf(out, "decode, the function has an error and no arguments, and such a contract reverts. The names of the\n")
		fmt.Fprintf(out, "function and its parameters are those that the contract's author chose, so they don't show what the\n")
		fmt.Fprintf(out, "code does with them. The text output shortens long bytes; -json has them all.\n\n")
		fmt.Fprintf(out, "Flags must come before the address.\n\n")
		flags.PrintDefaults()
	}
	if err := parse(flags, args, -1); err != nil {
		return err
	}
	callSet, dataSet := isSet(flags, "call"), isSet(flags, "data")
	switch {
	case callSet && (dataSet || flags.NArg() != 0):
		return usageError("-call takes no -data or address")
	case callSet && *callFlag < 1:
		return usageError("-call must be at least 1")
	case !callSet && (!dataSet || flags.NArg() != 1):
		flags.Usage()
		return usageError("")
	}
	safe, err := openSafe(ctx, e, *requestFile)
	if err != nil {
		return err
	}

	report := decodeReport{ChainID: safe.ChainID, SafeBlock: safe.SafeBlock}
	var (
		address ethrpc.Address
		data    ethrpc.Bytes
	)
	if callSet {
		calls, err := checks.Calls(ctx, ethrpc.NewDialer(e.cfg.RPCs), safe.request)
		if err != nil {
			return err
		}
		if *callFlag > len(calls.Calls) {
			return usageError(fmt.Sprintf("-call %d: the transaction makes %d calls", *callFlag, len(calls.Calls)))
		}
		c := calls.Calls[*callFlag-1]
		address, data, report.Call = c.To.Address, c.Data, *callFlag
	} else {
		if address, err = ethrpc.ParseAddress(flags.Arg(0)); err != nil {
			return usageError(fmt.Sprintf("address %q: %v", flags.Arg(0), err))
		}
		if err := data.UnmarshalText([]byte(*dataFlag)); err != nil {
			return usageError(fmt.Sprintf("-data: %v", err))
		}
	}

	repo := sourcify.NewClient(cmp.Or(e.cfg.Sourcify, sourcify.DefaultURL))
	if report.Report, err = calldecode.Decode(ctx, safe.eth, repo, safe.ChainID, ethrpc.BlockNumber(safe.SafeBlock), address, data); err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(e.stdout, report)
	}
	r := report.Report
	if report.Call > 0 {
		fmt.Fprintf(e.stdout, "Call %d, to %s on chain %d, as of block %d\n", report.Call, r.Address, report.ChainID, report.SafeBlock)
	} else {
		fmt.Fprintf(e.stdout, "Call to %s on chain %d, as of block %d\n", r.Address, report.ChainID, report.SafeBlock)
	}
	fmt.Fprintf(e.stdout, "  Data      %s\n", dataText(r.Data))
	fmt.Fprintf(e.stdout, "  Contract  %s\n", lookupText(r.Contract))
	if r.Facet != nil {
		fmt.Fprintf(e.stdout, "  Facet     %s, %s, named by facetAddress(%s)\n", r.Facet.Address, lookupText(r.Facet), r.Selector)
	}
	f := r.Function
	if f == nil {
		fmt.Fprintf(e.stdout, "  Function  unknown: %s\n", r.Reason)
		return nil
	}
	fmt.Fprintf(e.stdout, "  Function  %s, %s, from the %s's ABI\n", f.Signature, f.StateMutability, f.ABI)
	if f.Args == nil {
		fmt.Fprintf(e.stdout, "  Error     the arguments don't decode: %s\n", f.Error)
		return nil
	}
	fmt.Fprintf(e.stdout, "\nArguments\n")
	if len(f.Args) == 0 {
		fmt.Fprintf(e.stdout, "  none\n")
	}
	writeValues(e, f.Args, "  ")
	return nil
}

// dataText describes call data, shortened if it is long.
func dataText(data ethrpc.Bytes) string {
	if len(data) == 0 {
		return "none"
	}
	if len(data) > maxTextBytes {
		// formatValue gives the length of the data that it shortens.
		return formatValue(data)
	}
	return fmt.Sprintf("%s (%d bytes)", data, len(data))
}

// lookupText describes the lookup of a contract in Sourcify on one line.
func lookupText(l *sourcify.Lookup) string {
	switch {
	case l.Status == sourcify.NoCode:
		return "no code"
	case l.Status == sourcify.Unverified:
		return fmt.Sprintf("code %s (%d bytes), not verified by Sourcify (%s, observed %s)",
			l.CodeHash, l.CodeSize, l.Source.URL, l.Source.ObservedAt.Format("2006-01-02T15:04:05Z07:00"))
	}
	s := l.Source
	return fmt.Sprintf("%q, code %s (%d bytes), verified by Sourcify (match %s, runtime %s; %s, observed %s)",
		s.Contract, l.CodeHash, l.CodeSize, s.Match, s.RuntimeMatch, s.URL, s.ObservedAt.Format("2006-01-02T15:04:05Z07:00"))
}

// safeName matches the names that writeValues prints as they are. Others are
// quoted, since names come from an ABI that anyone can verify.
var safeName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// writeValues prints decoded values, one per line, with the fields and elements
// of tuples and arrays indented below them.
func writeValues(e *env, values []solabi.Value, indent string) {
	for i, v := range values {
		name := v.Name
		switch {
		case name == "":
			name = "[" + strconv.Itoa(i) + "]"
		case !safeName.MatchString(name):
			name = strconv.Quote(name)
		}
		if nested, ok := v.Value.([]solabi.Value); ok {
			fmt.Fprintf(e.stdout, "%s%s  %s\n", indent, name, v.Type)
			writeValues(e, nested, indent+"  ")
			continue
		}
		fmt.Fprintf(e.stdout, "%s%s  %s  %s\n", indent, name, v.Type, strings.TrimSpace(formatValue(v.Value)))
	}
}
