//go:build integration

package client_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"testing"
	"time"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/MeteoraAg/dbc-go/client"
	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/common"
	"github.com/MeteoraAg/dbc-go/helpers"
	"github.com/MeteoraAg/dbc-go/instructions"
	"github.com/MeteoraAg/dbc-go/internal/testvalidator"
	"github.com/MeteoraAg/dbc-go/quote"
)

// env is one validator with a config and pool created through the client.
type env struct {
	v        *testvalidator.Validator
	c        *client.DbcClient
	trader   solana.PrivateKey // genesis payer
	partner  solana.PrivateKey // config fee claimer
	creator  solana.PrivateKey // pool creator
	config   solana.PublicKey
	pool     solana.PublicKey
	baseMint solana.PublicKey
	params   dbc.ConfigParameters
	feeSum   uint64 // sum of quoted trading fees, all in the quote token
}

// TestClient runs every client method against the program on a local validator.
// Subtests share one pool and run in order; each needs the ones before it.
func TestClient(t *testing.T) {
	v := testvalidator.Start(t)
	c, err := client.NewDbcClient(v.URL)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{v: v, c: c, trader: v.Payer, partner: newFunded(t, v), creator: newFunded(t, v), params: testConfigParameters()}
	ctx := context.Background()
	var t22 market

	steps := []struct {
		name string
		run  func(*testing.T)
	}{
		{"CreateConfig", func(t *testing.T) { e.createConfig(ctx, t) }},
		{"GetPoolConfig", func(t *testing.T) { e.getPoolConfig(ctx, t) }},
		{"CreatePool", func(t *testing.T) { e.createPool(ctx, t) }},
		{"GetPool", func(t *testing.T) { e.getPool(ctx, t) }},
		{"SwapQuoteRejectsOtherConfig", func(t *testing.T) { e.swapQuoteOtherConfig(ctx, t) }},
		{"SwapBuyExactIn", func(t *testing.T) { e.swap(ctx, t, false, quote.ExactIn, 100_000_000) }},
		{"SwapBuyPartialFill", func(t *testing.T) { e.swap(ctx, t, false, quote.PartialFill, 50_000_000) }},
		{"SwapBuyExactOut", func(t *testing.T) { e.swap(ctx, t, false, quote.ExactOut, 10_000_000) }},
		{"SwapSellExactIn", func(t *testing.T) { e.swap(ctx, t, true, quote.ExactIn, 20_000_000) }},
		{"SwapSellPartialFill", func(t *testing.T) { e.swap(ctx, t, true, quote.PartialFill, 10_000_000) }},
		{"SwapSellExactOut", func(t *testing.T) { e.swap(ctx, t, true, quote.ExactOut, 5_000_000) }},
		{"SwapBuyWithReferral", func(t *testing.T) { e.swapWithReferral(ctx, t, false) }},
		{"SwapSellWithReferral", func(t *testing.T) { e.swapWithReferral(ctx, t, true) }},
		{"SwapExactOutPastCurveOverflows", func(t *testing.T) { e.exactOutPastCurve(ctx, t) }},
		{"SwapRejectsOtherConfig", func(t *testing.T) { e.swapOtherConfig(ctx, t) }},
		{"GetPoolFeeMetrics", func(t *testing.T) { e.getPoolFeeMetrics(ctx, t) }},
		{"ClaimPartnerTradingFee", func(t *testing.T) { e.claimPartner(ctx, t) }},
		{"ClaimCreatorTradingFee", func(t *testing.T) { e.claimCreator(ctx, t) }},
		{"TransferPoolCreator", func(t *testing.T) { e.transferCreator(ctx, t) }},
		{"OriginalReadsMatchClient", func(t *testing.T) { e.originalReads(ctx, t) }},
		// The steps below use their own pools.
		{"SwapPartialFillToCurveEnd", func(t *testing.T) { e.partialFillToCurveEnd(ctx, t) }},
		{"CreateToken2022Config", func(t *testing.T) { e.createToken2022Config(ctx, t, &t22) }},
		{"CreatePoolRejectsToken2022", func(t *testing.T) { e.createPoolRejectsToken2022(ctx, t, &t22) }},
		{"CreateToken2022Pool", func(t *testing.T) { e.createToken2022Pool(ctx, t, &t22) }},
		{"SwapToken2022BaseMint", func(t *testing.T) { e.swapToken2022(ctx, t, &t22) }},
	}
	for _, s := range steps {
		if !t.Run(s.name, s.run) {
			t.Fatalf("%s failed; later steps depend on it", s.name)
		}
	}
}

func (e *env) createConfig(ctx context.Context, t *testing.T) {
	config := solana.NewWallet()
	ix, err := e.c.CreateConfig(ctx, client.CreateConfigParams{
		Config:           config.PublicKey(),
		FeeClaimer:       e.partner.PublicKey(),
		LeftoverReceiver: e.partner.PublicKey(),
		QuoteMint:        solana.WrappedSol,
		Payer:            e.trader.PublicKey(),
		Parameters:       e.params,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, []solana.Instruction{ix}, e.trader, config.PrivateKey)
	e.config = config.PublicKey()
}

func (e *env) getPoolConfig(ctx context.Context, t *testing.T) {
	cfg, err := e.c.GetPoolConfig(ctx, e.config)
	if err != nil {
		t.Fatal(err)
	}
	p := e.params
	checkKey(t, "quote mint", cfg.QuoteMint, solana.WrappedSol)
	checkKey(t, "fee claimer", cfg.FeeClaimer, e.partner.PublicKey())
	checkKey(t, "leftover receiver", cfg.LeftoverReceiver, e.partner.PublicKey())
	checkEqual(t, "cliff fee", cfg.PoolFees.BaseFee.CliffFeeNumerator, p.PoolFees.BaseFee.CliffFeeNumerator)
	checkEqual(t, "dynamic fee on", uint64(cfg.PoolFees.DynamicFee.Initialized), 0)
	checkEqual(t, "migration threshold", cfg.MigrationQuoteThreshold, p.MigrationQuoteThreshold)
	checkEqual(t, "creator fee %", uint64(cfg.CreatorTradingFeePercentage), uint64(p.CreatorTradingFeePercentage))
	checkEqual(t, "token decimal", uint64(cfg.TokenDecimal), uint64(p.TokenDecimal))
	checkEqual(t, "migration option", uint64(cfg.MigrationOption), uint64(p.MigrationOption))
	if cfg.SqrtStartPrice != p.SqrtStartPrice {
		t.Errorf("sqrt start price = %v, want %v", cfg.SqrtStartPrice, p.SqrtStartPrice)
	}
	for i, pt := range p.Curve {
		if cfg.Curve[i].SqrtPrice != pt.SqrtPrice || cfg.Curve[i].Liquidity != pt.Liquidity {
			t.Errorf("curve point %d = %+v, want %+v", i, cfg.Curve[i], pt)
		}
	}
}

func (e *env) createPool(ctx context.Context, t *testing.T) {
	baseMint := solana.NewWallet()
	ixs, err := e.c.CreatePool(ctx, client.CreatePoolParams{
		Config:   e.config,
		BaseMint: baseMint.PublicKey(),
		Creator:  e.creator.PublicKey(),
		Payer:    e.trader.PublicKey(),
		Name:     "Client Test",
		Symbol:   "CLT",
		URI:      "https://example.com/clt.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, ixs, e.trader, baseMint.PrivateKey, e.creator)
	e.baseMint = baseMint.PublicKey()
	e.pool = helpers.DeriveDbcPoolPDA(solana.WrappedSol, e.baseMint, e.config)
}

func (e *env) getPool(ctx context.Context, t *testing.T) {
	p, err := e.c.GetPool(ctx, e.pool)
	if err != nil {
		t.Fatal(err)
	}
	s := p.PoolState
	checkKey(t, "config", s.Config, e.config)
	checkKey(t, "creator", s.Creator, e.creator.PublicKey())
	checkKey(t, "base mint", s.BaseMint, e.baseMint)
	checkKey(t, "base vault", s.BaseVault, helpers.DeriveTokenVaultPDA(e.pool, e.baseMint))
	checkKey(t, "quote vault", s.QuoteVault, helpers.DeriveTokenVaultPDA(e.pool, solana.WrappedSol))
	checkEqual(t, "base reserve", s.BaseReserve, e.balance(t, s.BaseVault))
	checkEqual(t, "quote reserve", s.QuoteReserve, 0)
	if s.SqrtPrice != e.params.SqrtStartPrice {
		t.Errorf("sqrt price = %v, want start price %v", s.SqrtPrice, e.params.SqrtStartPrice)
	}
}

func (e *env) swapQuoteOtherConfig(ctx context.Context, t *testing.T) {
	pool, cfg := e.read(ctx, t)
	_, err := e.c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress:   solana.NewWallet().PublicKey(),
		SwapQuoteParams: quote.SwapQuoteParams{Pool: pool, Config: cfg, Amount: 1},
	})
	if !errors.Is(err, client.ErrPoolConfigMismatch) {
		t.Fatalf("err = %v, want ErrPoolConfigMismatch", err)
	}
}

func (e *env) swapOtherConfig(ctx context.Context, t *testing.T) {
	_, err := e.c.Swap(ctx, client.SwapParams{
		Pool: e.pool, Config: solana.NewWallet().PublicKey(), Owner: e.trader.PublicKey(), Amount: 1,
	})
	if !errors.Is(err, client.ErrPoolConfigMismatch) {
		t.Fatalf("err = %v, want ErrPoolConfigMismatch", err)
	}
}

// market is a pool plus what a swap test needs to find and check its accounts.
type market struct {
	config, pool, baseMint solana.PublicKey
	baseProgram            solana.PublicKey // token program that owns baseMint
}

// main is the pool TestClient creates through the client.
func (e *env) mainMarket() market {
	return market{config: e.config, pool: e.pool, baseMint: e.baseMint, baseProgram: solana.TokenProgramID}
}

// swap runs swapOn on the main pool and adds its trading fee to feeSum.
func (e *env) swap(ctx context.Context, t *testing.T, sell bool, mode quote.SwapMode, amount uint64) {
	q := e.swapOn(ctx, t, e.mainMarket(), sell, mode, amount, nil)
	e.feeSum += q.TradingFee
}

// swapOn quotes, swaps with the quote as the limit, and checks every quoted number on chain.
// referral is the referrer's wrapped SOL account, or nil. It returns the quote.
func (e *env) swapOn(ctx context.Context, t *testing.T, m market, sell bool, mode quote.SwapMode, amount uint64, referral *solana.PublicKey) client.SwapQuoteResult {
	pool, cfg := e.readOn(ctx, t, m)
	slot, ts := e.clock(ctx, t)
	q, err := e.c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress: m.config,
		SwapQuoteParams: quote.SwapQuoteParams{
			Pool: pool, Config: cfg, SwapBaseForQuote: sell, SwapMode: mode, Amount: amount,
			HasReferral: referral != nil, CurrentSlot: slot, CurrentTimestamp: ts,
		},
	})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}
	limit := q.MinimumAmountOut
	if mode == quote.ExactOut {
		limit = q.MaximumAmountIn
	}
	ixs, err := e.c.Swap(ctx, client.SwapParams{
		Pool: m.pool, Config: m.config, Owner: e.trader.PublicKey(),
		SwapBaseForQuote: sell, SwapMode: mode, Amount: amount, Limit: limit, ReferralTokenAccount: referral,
	})
	if err != nil {
		t.Fatal(err)
	}

	baseATA := ataFor(t, e.trader.PublicKey(), m.baseMint, m.baseProgram)
	wsolATA := ataFor(t, e.trader.PublicKey(), solana.WrappedSol, solana.TokenProgramID)
	baseBefore, wsolBefore := e.balanceOrZero(t, baseATA), e.balanceOrZero(t, wsolATA)
	var refBefore uint64
	if referral != nil {
		refBefore = e.balance(t, *referral)
	}
	sig := e.send(t, ixs, e.trader)
	baseAfter, wsolAfter := e.balanceOrZero(t, baseATA), e.balanceOrZero(t, wsolATA)
	t.Logf("%s: in %d, out %d, trading fee %d, referral fee %d", sig, q.AmountIn, q.AmountOut, q.TradingFee, q.ReferralFee)

	if sell {
		checkEqual(t, "base spent", baseBefore-baseAfter, q.AmountIn)
		checkEqual(t, "SOL received", wsolAfter-wsolBefore, q.AmountOut)
	} else {
		// Swap wraps Amount (or Limit for exact-out) and the pool takes AmountIn of it.
		wrapped := amount
		if mode == quote.ExactOut {
			wrapped = limit
		}
		checkEqual(t, "base received", baseAfter-baseBefore, q.AmountOut)
		checkEqual(t, "SOL left after swap", wsolAfter-wsolBefore, wrapped-q.AmountIn)
	}
	after, _ := e.readOn(ctx, t, m)
	before, now := pool.PoolState, after.PoolState
	// Test configs collect fees in the quote token in both directions.
	checkEqual(t, "trading fee", now.Metrics.TotalTradingQuoteFee-before.Metrics.TotalTradingQuoteFee, q.TradingFee)
	checkEqual(t, "protocol fee", now.Metrics.TotalProtocolQuoteFee-before.Metrics.TotalProtocolQuoteFee, q.ProtocolFee)
	if referral != nil {
		checkEqual(t, "referral fee received", e.balance(t, *referral)-refBefore, q.ReferralFee)
	} else {
		checkEqual(t, "referral fee", q.ReferralFee, 0)
	}
	if got := now.SqrtPrice.BigInt(); got.Cmp(q.NextSqrtPrice) != 0 {
		t.Errorf("sqrt price = %s, quote %s", got, q.NextSqrtPrice)
	}
	return q
}

func (e *env) getPoolFeeMetrics(ctx context.Context, t *testing.T) {
	m, err := e.c.GetPoolFeeMetrics(ctx, e.pool)
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := e.read(ctx, t)
	s := pool.PoolState
	checkEqual(t, "partner quote fee", m.Current.PartnerQuoteFee, s.PartnerQuoteFee)
	checkEqual(t, "partner base fee", m.Current.PartnerBaseFee, s.PartnerBaseFee)
	checkEqual(t, "creator quote fee", m.Current.CreatorQuoteFee, s.CreatorQuoteFee)
	checkEqual(t, "creator base fee", m.Current.CreatorBaseFee, s.CreatorBaseFee)
	checkEqual(t, "total trading quote fee", m.Total.TotalTradingQuoteFee, s.Metrics.TotalTradingQuoteFee)
	checkEqual(t, "total trading base fee", m.Total.TotalTradingBaseFee, s.Metrics.TotalTradingBaseFee)
	checkEqual(t, "total trading quote fee vs quotes", m.Total.TotalTradingQuoteFee, e.feeSum)
	checkEqual(t, "partner + creator quote fee", m.Current.PartnerQuoteFee+m.Current.CreatorQuoteFee, e.feeSum)
	// A 30% creator share makes a swapped partner/creator field show up here.
	if m.Current.CreatorQuoteFee == 0 || m.Current.CreatorQuoteFee >= m.Current.PartnerQuoteFee {
		t.Errorf("creator fee %d should be a nonzero minority of partner fee %d", m.Current.CreatorQuoteFee, m.Current.PartnerQuoteFee)
	}
}

func (e *env) claimPartner(ctx context.Context, t *testing.T) {
	before, _ := e.read(ctx, t)
	ixs, err := e.c.ClaimPartnerTradingFee(ctx, client.ClaimPartnerTradingFeeParams{
		Pool: e.pool, FeeClaimer: e.partner.PublicKey(), MaxBaseAmount: math.MaxUint64, MaxQuoteAmount: math.MaxUint64,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, ixs, e.partner)
	after, _ := e.read(ctx, t)
	checkEqual(t, "partner SOL received", e.balance(t, ataFor(t, e.partner.PublicKey(), solana.WrappedSol, solana.TokenProgramID)), before.PoolState.PartnerQuoteFee)
	checkEqual(t, "partner quote fee left", after.PoolState.PartnerQuoteFee, 0)
	checkEqual(t, "creator quote fee untouched", after.PoolState.CreatorQuoteFee, before.PoolState.CreatorQuoteFee)
}

func (e *env) claimCreator(ctx context.Context, t *testing.T) {
	before, _ := e.read(ctx, t)
	ixs, err := e.c.ClaimCreatorTradingFee(ctx, client.ClaimCreatorTradingFeeParams{
		Pool: e.pool, Creator: e.creator.PublicKey(), MaxBaseAmount: math.MaxUint64, MaxQuoteAmount: math.MaxUint64,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, ixs, e.creator)
	after, _ := e.read(ctx, t)
	checkEqual(t, "creator SOL received", e.balance(t, ataFor(t, e.creator.PublicKey(), solana.WrappedSol, solana.TokenProgramID)), before.PoolState.CreatorQuoteFee)
	checkEqual(t, "creator quote fee left", after.PoolState.CreatorQuoteFee, 0)
}

func (e *env) transferCreator(ctx context.Context, t *testing.T) {
	newCreator := solana.NewWallet().PublicKey()
	ix, err := e.c.TransferPoolCreator(ctx, client.TransferPoolCreatorParams{
		Pool: e.pool, Creator: e.creator.PublicKey(), NewCreator: newCreator,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, []solana.Instruction{ix}, e.creator)
	pool, _ := e.read(ctx, t)
	checkKey(t, "creator", pool.PoolState.Creator, newCreator)
}

// originalReads checks the original instructions.GetPool, GetPoolConfig and GetPoolFeeMetrics
// against the client. They read at the node's default (finalized) commitment, so retry until
// the last transaction is finalized.
func (e *env) originalReads(ctx context.Context, t *testing.T) {
	pool, cfg := e.read(ctx, t)
	m, err := e.c.GetPoolFeeMetrics(ctx, e.pool)
	if err != nil {
		t.Fatal(err)
	}
	s := pool.PoolState
	deadline := time.Now().Add(60 * time.Second)
	for {
		diff := originalReadsDiff(ctx, e, s, cfg, m)
		if diff == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("original reads never matched the client: %s", diff)
		}
		time.Sleep(time.Second)
	}
}

// originalReadsDiff returns the first difference between the original reads and the client's, or "".
func originalReadsDiff(ctx context.Context, e *env, s dbc.PoolState, cfg *dbc.PoolConfig, m *common.PoolFeeMetrics) string {
	op, err := instructions.GetPool(ctx, e.pool, e.v.RPC)
	if err != nil {
		return "GetPool: " + err.Error()
	}
	oc, err := instructions.GetPoolConfig(ctx, e.config, e.v.RPC)
	if err != nil {
		return "GetPoolConfig: " + err.Error()
	}
	om, err := instructions.GetPoolFeeMetrics(ctx, e.pool, e.v.RPC)
	if err != nil {
		return "GetPoolFeeMetrics: " + err.Error()
	}
	checks := []struct {
		name      string
		old, want any
	}{
		{"pool creator", op.Creator, s.Creator},
		{"pool config", op.Config, s.Config},
		{"pool base mint", op.BaseMint, s.BaseMint},
		{"pool sqrt price", [2]uint64{op.SqrtPrice.Lo, op.SqrtPrice.Hi}, [2]uint64{s.SqrtPrice.Lo, s.SqrtPrice.Hi}},
		{"pool quote reserve", op.QuoteReserve, s.QuoteReserve},
		{"pool trading quote fee", op.Metrics.TotalTradingQuoteFee, s.Metrics.TotalTradingQuoteFee},
		{"config quote mint", oc.QuoteMint, cfg.QuoteMint},
		{"config fee claimer", oc.FeeClaimer, cfg.FeeClaimer},
		{"config cliff fee", oc.PoolFees.BaseFee.CliffFeeNumerator, cfg.PoolFees.BaseFee.CliffFeeNumerator},
		{"config migration threshold", oc.MigrationQuoteThreshold, cfg.MigrationQuoteThreshold},
		{"fee metrics", *om, *m},
	}
	for _, c := range checks {
		if c.old != c.want {
			return fmt.Sprintf("%s: original %v, client %v", c.name, c.old, c.want)
		}
	}
	return ""
}

// read returns the main pool and its config through the client.
func (e *env) read(ctx context.Context, t *testing.T) (*dbc.VirtualPool, *dbc.PoolConfig) {
	t.Helper()
	return e.readOn(ctx, t, e.mainMarket())
}

// readOn returns a pool and its config through the client.
func (e *env) readOn(ctx context.Context, t *testing.T, m market) (*dbc.VirtualPool, *dbc.PoolConfig) {
	t.Helper()
	pool, err := e.c.GetPool(ctx, m.pool)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := e.c.GetPoolConfig(ctx, m.config)
	if err != nil {
		t.Fatal(err)
	}
	return pool, cfg
}

// clock returns the latest confirmed slot and its block time. Test configs have a flat fee, so a later slot at swap time gives the same result.
func (e *env) clock(ctx context.Context, t *testing.T) (uint64, uint64) {
	t.Helper()
	slot, err := e.v.RPC.GetSlot(ctx, rpc.CommitmentConfirmed)
	if err != nil {
		t.Fatal(err)
	}
	bt, err := e.v.RPC.GetBlockTime(ctx, slot)
	if err != nil || bt == nil {
		t.Fatalf("block time of slot %d: %v", slot, err)
	}
	return slot, uint64(*bt)
}

func (e *env) send(t *testing.T, ixs []solana.Instruction, signers ...solana.PrivateKey) solana.Signature {
	t.Helper()
	sig, err := e.v.Send(context.Background(), ixs, signers...)
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

// ataFor returns owner's associated token account for a mint owned by tokenProgram.
func ataFor(t *testing.T, owner, mint, tokenProgram solana.PublicKey) solana.PublicKey {
	t.Helper()
	a, _, err := solana.FindAssociatedTokenAddressWithProgram(owner, mint, tokenProgram)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// balance returns a token account's raw amount.
func (e *env) balance(t *testing.T, account solana.PublicKey) uint64 {
	t.Helper()
	res, err := e.v.RPC.GetTokenAccountBalance(context.Background(), account, rpc.CommitmentConfirmed)
	if err != nil {
		t.Fatalf("token balance of %s: %v", account, err)
	}
	n, err := strconv.ParseUint(res.Value.Amount, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// balanceOrZero is balance, or 0 if the account does not exist yet.
func (e *env) balanceOrZero(t *testing.T, account solana.PublicKey) uint64 {
	t.Helper()
	_, err := e.v.RPC.GetAccountInfoWithOpts(context.Background(), account, &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentConfirmed})
	if errors.Is(err, rpc.ErrNotFound) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return e.balance(t, account)
}

// newFunded returns a new keypair holding 2 SOL from the genesis payer.
func newFunded(t *testing.T, v *testvalidator.Validator) solana.PrivateKey {
	t.Helper()
	w := solana.NewWallet()
	ix := system.NewTransferInstruction(2_000_000_000, v.Payer.PublicKey(), w.PublicKey()).Build()
	if _, err := v.Send(context.Background(), []solana.Instruction{ix}, v.Payer); err != nil {
		t.Fatalf("fund %s: %v", w.PublicKey(), err)
	}
	return w.PrivateKey
}

func checkEqual(t *testing.T, what string, got, want uint64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d, want %d", what, got, want)
	}
}

func checkKey(t *testing.T, what string, got, want solana.PublicKey) {
	t.Helper()
	if !got.Equals(want) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

// testConfigParameters is a SOL-quoted config: 1% flat fee split 70/30 between partner and
// creator, fees in the quote token, 16-point curve, migration to DAMM v2 at 5 SOL.
func testConfigParameters() dbc.ConfigParameters {
	minSqrtPrice := big.NewInt(4295048016)
	maxSqrtPrice, _ := new(big.Int).SetString("79226673521066979257578248091", 10)
	u64Max := new(big.Int).SetUint64(math.MaxUint64)

	curve := make([]dbc.LiquidityDistributionParameters, 0, 16)
	for i := int64(1); i <= 16; i++ {
		sqrtPrice := new(big.Int).Div(new(big.Int).Mul(maxSqrtPrice, big.NewInt(i*5)), big.NewInt(100))
		if i == 16 {
			sqrtPrice = maxSqrtPrice
		}
		curve = append(curve, dbc.LiquidityDistributionParameters{
			SqrtPrice: toUint128(sqrtPrice),
			Liquidity: toUint128(new(big.Int).Lsh(u64Max, uint(30+i))),
		})
	}
	return dbc.ConfigParameters{
		PoolFees:                    dbc.PoolFeeParameters{BaseFee: dbc.BaseFeeParameters{CliffFeeNumerator: 10_000_000}}, // 1% of 1e9
		MigrationOption:             1,                                                                                    // DAMM v2
		TokenDecimal:                6,
		MigrationQuoteThreshold:     5_000_000_000,
		CreatorTradingFeePercentage: 30,
		PartnerPermanentLockedLiquidityPercentage: 95,
		CreatorPermanentLockedLiquidityPercentage: 5,
		SqrtStartPrice: toUint128(new(big.Int).Lsh(minSqrtPrice, 32)),
		Curve:          curve,
	}
}

// toUint128 converts a non-negative big.Int below 2^128 to a Borsh u128.
func toUint128(x *big.Int) bin.Uint128 {
	lo := new(big.Int).And(x, new(big.Int).SetUint64(math.MaxUint64))
	return bin.Uint128{Lo: lo.Uint64(), Hi: new(big.Int).Rsh(x, 64).Uint64()}
}
