package client

import (
	"context"
	"fmt"

	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/programs/token"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/quote"
)

// SwapQuoteParams is the input to SwapQuote: the quote inputs plus the config's address.
type SwapQuoteParams struct {
	// ConfigAddress is the address of Config. SwapQuote fails if Pool belongs to another config.
	ConfigAddress solana.PublicKey
	quote.SwapQuoteParams
}

// SwapQuoteResult is what the program would do with the swap.
type SwapQuoteResult = quote.SwapQuoteResult

// SwapQuote returns the swap's result with the program's math. It makes no RPC call.
func (c *DbcClient) SwapQuote(p SwapQuoteParams) (SwapQuoteResult, error) {
	if p.Pool != nil && !p.Pool.PoolState.Config.Equals(p.ConfigAddress) {
		return SwapQuoteResult{}, fmt.Errorf("%w: pool has config %s, not %s", ErrPoolConfigMismatch, p.Pool.PoolState.Config, p.ConfigAddress)
	}
	return quote.SwapQuote(p.SwapQuoteParams)
}

// SwapParams is the input to Swap.
type SwapParams struct {
	// Pool and Config are the pool and its config. Swap fails if they do not match.
	Pool   solana.PublicKey
	Config solana.PublicKey
	// Owner signs, pays for token account creation, and owns the input and output token accounts.
	Owner solana.PublicKey
	// SwapBaseForQuote is true to sell base for quote, false to buy base with quote.
	SwapBaseForQuote bool
	// SwapMode selects exact-in, partial fill or exact-out.
	SwapMode quote.SwapMode
	// Amount is the input for ExactIn and PartialFill, and the output for ExactOut.
	Amount uint64
	// Limit is the minimum output for ExactIn and PartialFill, and the maximum input for
	// ExactOut. Pass the quote's MinimumAmountOut or MaximumAmountIn.
	Limit uint64
	// ReferralTokenAccount receives the referral fee, or nil for no referral.
	ReferralTokenAccount *solana.PublicKey
}

// Swap returns the instructions for a swap2: create the owner's token accounts if
// missing, wrap SOL when the input is wrapped SOL, then swap. It reads the pool, its
// config and both mints, so the pool must already exist: it cannot build the first swap in
// the pool's creation transaction. Wrapped SOL received or left over stays wrapped.
func (c *DbcClient) Swap(ctx context.Context, p SwapParams) ([]solana.Instruction, error) {
	if p.SwapMode > quote.ExactOut {
		return nil, fmt.Errorf("%w: swap mode %d", ErrInvalidParams, p.SwapMode)
	}
	pool, cfg, err := c.poolAndConfig(ctx, p.Pool, p.Config)
	if err != nil {
		return nil, err
	}
	programs, err := c.tokenPrograms(ctx, pool.BaseMint, cfg.QuoteMint)
	if err != nil {
		return nil, err
	}
	baseProgram, quoteProgram := programs[0], programs[1]

	var ixs []solana.Instruction
	createBase, baseATA, err := createATA(p.Owner, p.Owner, pool.BaseMint, baseProgram)
	if err != nil {
		return nil, err
	}
	createQuote, quoteATA, err := createATA(p.Owner, p.Owner, cfg.QuoteMint, quoteProgram)
	if err != nil {
		return nil, err
	}
	ixs = append(ixs, createBase, createQuote)

	input, output := quoteATA, baseATA
	if p.SwapBaseForQuote {
		input, output = baseATA, quoteATA
	}
	if !p.SwapBaseForQuote && cfg.QuoteMint.Equals(solana.WrappedSol) {
		// ExactOut spends at most Limit; the other modes spend at most Amount.
		wrap := p.Amount
		if p.SwapMode == quote.ExactOut {
			wrap = p.Limit
		}
		ixs = append(ixs,
			system.NewTransferInstruction(wrap, p.Owner, quoteATA).Build(),
			token.NewSyncNativeInstruction(quoteATA).Build(),
		)
	}

	b := dbc.NewSwap2InstructionBuilder().
		SetParams(dbc.SwapParameters2{Amount0: p.Amount, Amount1: p.Limit, SwapMode: uint8(p.SwapMode)}).
		SetPoolAuthorityAccount(poolAuthority).
		SetConfigAccount(p.Config).
		SetPoolAccount(p.Pool).
		SetInputTokenAccountAccount(input).
		SetOutputTokenAccountAccount(output).
		SetBaseVaultAccount(pool.BaseVault).
		SetQuoteVaultAccount(pool.QuoteVault).
		SetBaseMintAccount(pool.BaseMint).
		SetQuoteMintAccount(cfg.QuoteMint).
		SetPayerAccount(p.Owner).
		SetTokenBaseProgramAccount(baseProgram).
		SetTokenQuoteProgramAccount(quoteProgram).
		SetEventAuthorityAccount(eventAuthority).
		SetProgramAccount(dbc.ProgramID)
	// Left unset, the builder passes the DBC program ID, which the program reads as no referral.
	if p.ReferralTokenAccount != nil {
		b.SetReferralTokenAccountAccount(*p.ReferralTokenAccount)
	}
	// Rate-limited swaps need the instructions sysvar; other swaps accept and ignore it
	// (process_swap.rs), so always pass it.
	b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(solana.SysVarInstructionsPubkey))
	swap, err := b.ValidateAndBuild()
	if err != nil {
		return nil, fmt.Errorf("dbc client: build swap2: %w", err)
	}
	return append(ixs, swap), nil
}
