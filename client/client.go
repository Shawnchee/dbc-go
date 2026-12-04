// Package client builds DBC instructions and reads DBC accounts. Each method finds the
// accounts its instruction needs (PDAs, token accounts, token programs) and returns
// instructions, not transactions: the caller sets the blockhash, signs and sends.
package client

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	associatedtokenaccount "github.com/gagliardetto/solana-go/programs/associated-token-account"
	"github.com/gagliardetto/solana-go/rpc"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/common"
	"github.com/MeteoraAg/dbc-go/helpers"
)

var (
	// ErrPoolConfigMismatch means the pool does not belong to the given config.
	ErrPoolConfigMismatch = errors.New("dbc client: pool does not belong to config")
	// ErrUnsupported means the request needs something this client does not build.
	ErrUnsupported = errors.New("dbc client: unsupported")
	// ErrInvalidParams means a parameter is out of range.
	ErrInvalidParams = errors.New("dbc client: invalid parameters")
)

// commitment is used for every read, so a read sees transactions the caller just confirmed.
const commitment = rpc.CommitmentConfirmed

// DbcClient reads DBC accounts and builds DBC instructions over one RPC endpoint.
type DbcClient struct {
	rpc *rpc.Client
}

// NewDbcClient returns a client for the JSON-RPC endpoint at rpcURL (http or https).
func NewDbcClient(rpcURL string) (*DbcClient, error) {
	u, err := url.Parse(rpcURL)
	if err != nil {
		return nil, fmt.Errorf("dbc client: parse rpc url: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("dbc client: rpc url %q must be http(s)://host", rpcURL)
	}
	return &DbcClient{rpc: rpc.New(rpcURL)}, nil
}

// GetPool reads and decodes a VirtualPool account.
func (c *DbcClient) GetPool(ctx context.Context, pool solana.PublicKey) (*dbc.VirtualPool, error) {
	var out dbc.VirtualPool
	if err := c.readAccount(ctx, pool, &out); err != nil {
		return nil, fmt.Errorf("dbc client: pool %s: %w", pool, err)
	}
	return &out, nil
}

// GetPoolConfig reads and decodes a PoolConfig account.
func (c *DbcClient) GetPoolConfig(ctx context.Context, config solana.PublicKey) (*dbc.PoolConfig, error) {
	var out dbc.PoolConfig
	if err := c.readAccount(ctx, config, &out); err != nil {
		return nil, fmt.Errorf("dbc client: config %s: %w", config, err)
	}
	return &out, nil
}

// GetPoolFeeMetrics returns a pool's unclaimed partner and creator fees and its total trading fees.
func (c *DbcClient) GetPoolFeeMetrics(ctx context.Context, pool solana.PublicKey) (*common.PoolFeeMetrics, error) {
	p, err := c.GetPool(ctx, pool)
	if err != nil {
		return nil, err
	}
	s := p.PoolState
	m := &common.PoolFeeMetrics{}
	m.Current.PartnerBaseFee = s.PartnerBaseFee
	m.Current.PartnerQuoteFee = s.PartnerQuoteFee
	m.Current.CreatorBaseFee = s.CreatorBaseFee
	m.Current.CreatorQuoteFee = s.CreatorQuoteFee
	m.Total.TotalTradingBaseFee = s.Metrics.TotalTradingBaseFee
	m.Total.TotalTradingQuoteFee = s.Metrics.TotalTradingQuoteFee
	return m, nil
}

// readAccount fetches a DBC-owned account and Borsh-decodes it into out, which checks the discriminator.
func (c *DbcClient) readAccount(ctx context.Context, address solana.PublicKey, out any) error {
	acc, err := c.rpc.GetAccountInfoWithOpts(ctx, address, &rpc.GetAccountInfoOpts{Commitment: commitment})
	if err != nil {
		return err
	}
	if !acc.Value.Owner.Equals(dbc.ProgramID) {
		return fmt.Errorf("owned by %s, not the DBC program", acc.Value.Owner)
	}
	return bin.NewBorshDecoder(acc.GetBinary()).Decode(out)
}

// poolAndConfig reads a pool and its config, and fails if the pool belongs to another config.
func (c *DbcClient) poolAndConfig(ctx context.Context, pool, config solana.PublicKey) (*dbc.PoolState, *dbc.PoolConfig, error) {
	p, err := c.GetPool(ctx, pool)
	if err != nil {
		return nil, nil, err
	}
	if !p.PoolState.Config.Equals(config) {
		return nil, nil, fmt.Errorf("%w: pool %s has config %s, not %s", ErrPoolConfigMismatch, pool, p.PoolState.Config, config)
	}
	cfg, err := c.GetPoolConfig(ctx, config)
	if err != nil {
		return nil, nil, err
	}
	return &p.PoolState, cfg, nil
}

// tokenPrograms returns the token program that owns each mint: SPL Token or Token-2022.
func (c *DbcClient) tokenPrograms(ctx context.Context, mints ...solana.PublicKey) ([]solana.PublicKey, error) {
	res, err := c.rpc.GetMultipleAccountsWithOpts(ctx, mints, &rpc.GetMultipleAccountsOpts{Commitment: commitment})
	if err != nil {
		return nil, fmt.Errorf("dbc client: read mints: %w", err)
	}
	out := make([]solana.PublicKey, len(mints))
	for i, acc := range res.Value {
		if acc == nil {
			return nil, fmt.Errorf("dbc client: mint %s not found", mints[i])
		}
		if !acc.Owner.Equals(solana.TokenProgramID) && !acc.Owner.Equals(solana.Token2022ProgramID) {
			return nil, fmt.Errorf("dbc client: mint %s is owned by %s, not a token program", mints[i], acc.Owner)
		}
		out[i] = acc.Owner
	}
	return out, nil
}

// createATA creates owner's associated token account for mint if it does not exist yet.
func createATA(payer, owner, mint, tokenProgram solana.PublicKey) (solana.Instruction, solana.PublicKey, error) {
	ata, _, err := solana.FindAssociatedTokenAddressWithProgram(owner, mint, tokenProgram)
	if err != nil {
		return nil, solana.PublicKey{}, fmt.Errorf("dbc client: derive token account: %w", err)
	}
	ix := associatedtokenaccount.NewCreateIdempotentInstructionBuilder().
		SetPayer(payer).SetWallet(owner).SetMint(mint).SetTokenProgram(tokenProgram).Build()
	return ix, ata, nil
}

// eventAuthority and poolAuthority are fixed PDAs of the DBC program.
var (
	eventAuthority = helpers.DeriveEventAuthorityPDA()
	poolAuthority  = helpers.DerivePoolAuthorityPDA()
)
