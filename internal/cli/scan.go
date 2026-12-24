package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
	"github.com/safe-research/safenet-arbitration-bot/internal/txservice"
)

// defaultScanBlocks is how many blocks before the Safe block that the commands
// that read a Safe's history scan by default, which is about two weeks on
// Ethereum Mainnet. Public nodes answer a scan of a long history slowly, so it
// is bounded.
const defaultScanBlocks = 100_000

// safeRef is the Safe of a request, and the block to read its chain at, as of
// the proposal: the request's Safe block, without anything later.
type safeRef struct {
	Safe    ethrpc.Address
	ChainID uint64
	// SafeBlock is the request's Safe block.
	SafeBlock uint64
	// SafeTxHash is the hash of the request's Safe transaction, and Transaction the
	// transaction.
	SafeTxHash  ethrpc.Hash
	Transaction *safenet.SafeTransaction
	eth         *ethrpc.Client
	// request is the request, for the commands that need more of it.
	request *safenet.Request
}

// openSafe reads the request in the file at requestFile, as written by arbot
// info -json, and returns its Safe, with a client for the Safe's chain. An
// empty requestFile is a usage error.
func openSafe(ctx context.Context, e *env, requestFile string) (*safeRef, error) {
	if requestFile == "" {
		return nil, usageError("-request-file is required")
	}
	request, err := readRequest(requestFile)
	if err != nil {
		return nil, err
	}
	tx := request.Proposal.Transaction
	// A zero block would read the chain's first blocks instead of those before the
	// proposal.
	if tx.ChainID == nil || !tx.ChainID.IsUint64() || request.Proposal.SafeBlock == 0 {
		return nil, fmt.Errorf("request in %s has no Safe chain ID or block", requestFile)
	}
	s := &safeRef{Safe: tx.Safe, ChainID: tx.ChainID.Uint64(), SafeBlock: request.Proposal.SafeBlock, SafeTxHash: request.Proposal.SafeTxHash, Transaction: &tx, request: request}
	if s.eth, err = ethrpc.NewDialer(e.cfg.RPCs)(ctx, s.ChainID); err != nil {
		return nil, err
	}
	return s, nil
}

// chainRef is a chain to read as of the proposal of a request, which can be
// another chain than the Safe's, such as a bridge's destination.
type chainRef struct {
	ChainID uint64
	// Block is the last block of the chain before the proposal time: the request's
	// Safe block on the Safe's chain, its Ethereum block on Ethereum Mainnet, and
	// otherwise the block that a search for that time finds.
	Block uint64
	// Other is whether the chain isn't the Safe's chain, where the Safe's address
	// is another account, if any.
	Other bool
	eth   *ethrpc.Client
}

// chain returns the chain with the given ID, as of the proposal of the Safe's
// request, or the Safe's chain if chainID is zero.
func (s *safeRef) chain(ctx context.Context, e *env, chainID uint64) (*chainRef, error) {
	if chainID == 0 || chainID == s.ChainID {
		return &chainRef{ChainID: s.ChainID, Block: s.SafeBlock, eth: s.eth}, nil
	}
	eth, err := ethrpc.NewDialer(e.cfg.RPCs)(ctx, chainID)
	if err != nil {
		return nil, err
	}
	c := &chainRef{ChainID: chainID, Other: true, eth: eth}
	if p := s.request.Proposal; chainID == ethrpc.Mainnet && p.EthereumBlock != 0 {
		c.Block = p.EthereumBlock
		return c, nil
	}
	if s.request.Proposal.Time.IsZero() {
		return nil, fmt.Errorf("the request has no proposal time to find the last block before it on chain %d", chainID)
	}
	block, err := eth.SearchBlock(ctx, s.request.Proposal.Time)
	if err != nil {
		return nil, fmt.Errorf("chain %d: %w", chainID, err)
	}
	c.Block = uint64(block.Number)
	return c, nil
}

// scan is a range of a Safe's history that a command reads, as of the proposal
// of a request: the blocks of the Safe's chain up to the request's Safe block.
type scan struct {
	*safeRef
	// FromBlock and ToBlock are the first and last blocks of the range, which is
	// blocks long unless it starts at the first block of the chain. ToBlock is the
	// request's Safe block.
	FromBlock, ToBlock uint64
}

// openScan returns a scan of the last blocks up to the Safe block of the
// request in the file at requestFile, with a client for the Safe's chain. An
// empty requestFile or zero blocks is a usage error.
func openScan(ctx context.Context, e *env, requestFile string, blocks uint64) (*scan, error) {
	if requestFile == "" {
		return nil, usageError("-request-file is required")
	}
	if blocks == 0 {
		return nil, usageError("-blocks must be at least 1")
	}
	safe, err := openSafe(ctx, e, requestFile)
	if err != nil {
		return nil, err
	}
	return &scan{safeRef: safe, ToBlock: safe.SafeBlock, FromBlock: safe.SafeBlock - min(blocks-1, safe.SafeBlock)}, nil
}

// openRange returns the Safe of the request in the file at requestFile and,
// unless all is set, the first block of a scan of the last blocks blocks up to
// its Safe block. With all, the blocks are those that the Safe Transaction
// Service names, so the -blocks flag must not be set.
func openRange(ctx context.Context, e *env, flags *flag.FlagSet, requestFile string, blocks uint64, all bool) (*safeRef, *uint64, error) {
	if !all {
		scan, err := openScan(ctx, e, requestFile, blocks)
		if err != nil {
			return nil, nil, err
		}
		return scan.safeRef, &scan.FromBlock, nil
	}
	set := false
	flags.Visit(func(f *flag.Flag) { set = set || f.Name == "blocks" })
	if set {
		return nil, nil, usageError("-blocks doesn't apply with -all, which reads the blocks that the Safe Transaction Service names")
	}
	safe, err := openSafe(ctx, e, requestFile)
	return safe, nil, err
}

// txService returns a client for the Safe Transaction Service of the chain with
// the ID chainID, or nil if the configuration leaves it out.
func txService(e *env, chainID uint64) *txservice.Client {
	baseURL, ok := e.cfg.TxServices[chainID]
	if !ok {
		baseURL = txservice.DefaultURLs[chainID]
	}
	if baseURL == "" {
		return nil
	}
	return txservice.NewClient(baseURL, chainID)
}

// errNoTxService is the error of a command that needs the Safe Transaction
// Service of a chain that has none.
func errNoTxService(flag string, chainID uint64) error {
	return fmt.Errorf("%s needs the Safe Transaction Service of chain %d, which has none (see the txServices setting, where an empty URL leaves it out)", flag, chainID)
}
