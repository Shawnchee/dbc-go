//go:build integration

package client_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gagliardetto/solana-go"
	associatedtokenaccount "github.com/gagliardetto/solana-go/programs/associated-token-account"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/MeteoraAg/dbc-go/client"
	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/helpers"
	"github.com/MeteoraAg/dbc-go/quote"
)

// mathOverflow is the program's MathOverflow error (6000) as it appears in failed transaction logs.
const mathOverflow = "custom program error: 0x1770"

// swapWithReferral swaps on the main pool with a referrer's wrapped SOL account set.
func (e *env) swapWithReferral(ctx context.Context, t *testing.T, sell bool) {
	referrer := solana.NewWallet().PublicKey()
	ix := associatedtokenaccount.NewCreateIdempotentInstructionBuilder().
		SetPayer(e.trader.PublicKey()).SetWallet(referrer).SetMint(solana.WrappedSol).
		SetTokenProgram(solana.TokenProgramID).Build()
	e.send(t, []solana.Instruction{ix}, e.trader)
	ref := ataFor(t, referrer, solana.WrappedSol, solana.TokenProgramID)

	amount := uint64(50_000_000)
	if sell {
		amount = 10_000_000
	}
	q := e.swapOn(ctx, t, e.mainMarket(), sell, quote.ExactIn, amount, &ref)
	if q.ReferralFee == 0 {
		t.Error("referral fee is 0; the swap is too small to show the referral path")
	}
	e.feeSum += q.TradingFee
}

// exactOutPastCurve asks for more base than the curve holds. On this test curve the upper
// segments cost more than u64 lamports to cross, so the program's running sum overflows
// (MathOverflow) before the base runs out; the quote must fail the same way.
func (e *env) exactOutPastCurve(ctx context.Context, t *testing.T) {
	const amount = 10_000_000_000
	pool, cfg := e.read(ctx, t)
	slot, ts := e.clock(ctx, t)
	_, err := e.c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress: e.config,
		SwapQuoteParams: quote.SwapQuoteParams{
			Pool: pool, Config: cfg, SwapMode: quote.ExactOut, Amount: amount,
			CurrentSlot: slot, CurrentTimestamp: ts,
		},
	})
	if !errors.Is(err, quote.ErrMathOverflow) {
		t.Fatalf("quote err = %v, want ErrMathOverflow", err)
	}
	ixs, err := e.c.Swap(ctx, client.SwapParams{
		Pool: e.pool, Config: e.config, Owner: e.trader.PublicKey(),
		SwapMode: quote.ExactOut, Amount: amount, Limit: 1_000_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.v.Send(ctx, ixs, e.trader)
	if err == nil || !strings.Contains(err.Error(), mathOverflow) {
		t.Fatalf("send err = %v, want MathOverflow (%s)", err, mathOverflow)
	}
}

// partialFillToCurveEnd buys more than the curve has left on a new pool. The program
// takes only what reaches the migration price and leaves the rest in the buyer's account.
func (e *env) partialFillToCurveEnd(ctx context.Context, t *testing.T) {
	m := e.createPoolOn(ctx, t, e.config)
	amount := 2 * e.params.MigrationQuoteThreshold
	q := e.swapOn(ctx, t, m, false, quote.PartialFill, amount, nil)
	if q.AmountIn >= amount {
		t.Fatalf("quote took %d of %d; want a clipped input", q.AmountIn, amount)
	}
	pool, cfg := e.readOn(ctx, t, m)
	if pool.PoolState.SqrtPrice != cfg.MigrationSqrtPrice {
		t.Errorf("sqrt price = %v, want migration sqrt price %v", pool.PoolState.SqrtPrice, cfg.MigrationSqrtPrice)
	}
	if pool.PoolState.QuoteReserve < cfg.MigrationQuoteThreshold {
		t.Errorf("quote reserve %d below threshold %d", pool.PoolState.QuoteReserve, cfg.MigrationQuoteThreshold)
	}
	_, err := e.c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress:   m.config,
		SwapQuoteParams: quote.SwapQuoteParams{Pool: pool, Config: cfg, Amount: 1},
	})
	if !errors.Is(err, quote.ErrPoolIsCompleted) {
		t.Errorf("quote after completion: err = %v, want ErrPoolIsCompleted", err)
	}
}

// createPoolOn creates a pool with a new SPL Token base mint on config through the client.
func (e *env) createPoolOn(ctx context.Context, t *testing.T, config solana.PublicKey) market {
	t.Helper()
	baseMint := solana.NewWallet()
	ixs, err := e.c.CreatePool(ctx, client.CreatePoolParams{
		Config: config, BaseMint: baseMint.PublicKey(), Creator: e.creator.PublicKey(), Payer: e.trader.PublicKey(),
		Name: "Curve End", Symbol: "END", URI: "https://example.com/end.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, ixs, e.trader, baseMint.PrivateKey, e.creator)
	return market{
		config: config, pool: helpers.DeriveDbcPoolPDA(solana.WrappedSol, baseMint.PublicKey(), config),
		baseMint: baseMint.PublicKey(), baseProgram: solana.TokenProgramID,
	}
}

func (e *env) createToken2022Config(ctx context.Context, t *testing.T, m *market) {
	params := testConfigParameters()
	params.TokenType = 1 // Token-2022 (state/config.rs TokenType)
	config := solana.NewWallet()
	ix, err := e.c.CreateConfig(ctx, client.CreateConfigParams{
		Config: config.PublicKey(), FeeClaimer: e.partner.PublicKey(), LeftoverReceiver: e.partner.PublicKey(),
		QuoteMint: solana.WrappedSol, Payer: e.trader.PublicKey(), Parameters: params,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, []solana.Instruction{ix}, e.trader, config.PrivateKey)
	m.config = config.PublicKey()
}

func (e *env) createPoolRejectsToken2022(ctx context.Context, t *testing.T, m *market) {
	_, err := e.c.CreatePool(ctx, client.CreatePoolParams{
		Config: m.config, BaseMint: solana.NewWallet().PublicKey(), Creator: e.creator.PublicKey(),
		Payer: e.trader.PublicKey(), Name: "x", Symbol: "x", URI: "x",
	})
	if !errors.Is(err, client.ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

// createToken2022Pool uses the generated builder: CreatePool builds SPL Token base mints only.
func (e *env) createToken2022Pool(ctx context.Context, t *testing.T, m *market) {
	baseMint := solana.NewWallet()
	pool := helpers.DeriveDbcPoolPDA(solana.WrappedSol, baseMint.PublicKey(), m.config)
	ix, err := dbc.NewInitializeVirtualPoolWithToken2022InstructionBuilder().
		SetParams(dbc.InitializePoolParameters{Name: "Token 2022", Symbol: "T22", Uri: "https://example.com/t22.json"}).
		SetConfigAccount(m.config).
		SetPoolAuthorityAccount(helpers.DerivePoolAuthorityPDA()).
		SetCreatorAccount(e.creator.PublicKey()).
		SetBaseMintAccount(baseMint.PublicKey()).
		SetQuoteMintAccount(solana.WrappedSol).
		SetPoolAccount(pool).
		SetBaseVaultAccount(helpers.DeriveTokenVaultPDA(pool, baseMint.PublicKey())).
		SetQuoteVaultAccount(helpers.DeriveTokenVaultPDA(pool, solana.WrappedSol)).
		SetPayerAccount(e.trader.PublicKey()).
		SetTokenQuoteProgramAccount(solana.TokenProgramID).
		SetTokenProgramAccount(solana.Token2022ProgramID).
		SetSystemProgramAccount(solana.SystemProgramID).
		SetEventAuthorityAccount(helpers.DeriveEventAuthorityPDA()).
		SetProgramAccount(dbc.ProgramID).
		ValidateAndBuild()
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, []solana.Instruction{ix}, e.trader, baseMint.PrivateKey, e.creator)
	m.pool, m.baseMint, m.baseProgram = pool, baseMint.PublicKey(), solana.Token2022ProgramID
	checkOwner(ctx, t, e, "base mint", baseMint.PublicKey(), solana.Token2022ProgramID)
}

// swapToken2022 buys then sells on the Token-2022 pool. The buy creates the trader's base
// account, so its owner shows which token program Swap picked for the base mint.
func (e *env) swapToken2022(ctx context.Context, t *testing.T, m *market) {
	q := e.swapOn(ctx, t, *m, false, quote.ExactIn, 100_000_000, nil)
	checkOwner(ctx, t, e, "trader base account", ataFor(t, e.trader.PublicKey(), m.baseMint, solana.Token2022ProgramID), solana.Token2022ProgramID)
	e.swapOn(ctx, t, *m, true, quote.ExactIn, q.AmountOut/2, nil)
}

// checkOwner checks which program owns an account.
func checkOwner(ctx context.Context, t *testing.T, e *env, what string, account, want solana.PublicKey) {
	t.Helper()
	acc, err := e.v.RPC.GetAccountInfoWithOpts(ctx, account, &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentConfirmed})
	if err != nil {
		t.Fatalf("%s %s: %v", what, account, err)
	}
	checkKey(t, what+" owner", acc.Value.Owner, want)
}
