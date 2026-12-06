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
	associatedtokenaccount "github.com/gagliardetto/solana-go/programs/associated-token-account"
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

// Config collect fee modes (state/virtual_pool.rs CollectFeeMode).
const (
	collectQuoteToken  = 0
	collectOutputToken = 1
)

// landed is a checked swap: the quote at the clock the program saw, that clock, and
// whether the clock change since sending moved the quote.
type landed struct {
	client.SwapQuoteResult
	slot, timestamp uint64
	moved           bool
}

// swapOn quotes at the latest clock, swaps with that quote's limit, then quotes the
// pre-swap pool again at the landed transaction's slot and block time, which is what the
// program used, and checks every number on chain against that second quote.
// referral is a token account for the fee token, or nil.
func (e *env) swapOn(ctx context.Context, t *testing.T, m market, sell bool, mode quote.SwapMode, amount uint64, referral *solana.PublicKey) landed {
	pool, cfg := e.readOn(ctx, t, m)
	slot, ts := e.clock(ctx, t)
	sent := e.mustQuote(t, m, pool, cfg, sell, mode, amount, referral != nil, slot, ts)
	limit := limitOf(sent, mode)
	ixs, err := e.c.Swap(ctx, client.SwapParams{
		Pool: m.pool, Config: m.config, Owner: e.trader.PublicKey(),
		SwapBaseForQuote: sell, SwapMode: mode, Amount: amount, Limit: limit, ReferralTokenAccount: referral,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := pool.PoolState
	before := e.balancesOf(t, m, s.BaseVault, s.QuoteVault, referral)
	sig := e.send(t, ixs, e.trader)
	slot, ts = e.landedClock(ctx, t, sig)
	q := e.mustQuote(t, m, pool, cfg, sell, mode, amount, referral != nil, slot, ts)
	after, _ := e.readOn(ctx, t, m)
	l := landed{SwapQuoteResult: q, slot: slot, timestamp: ts, moved: sent.AmountIn != q.AmountIn || sent.AmountOut != q.AmountOut || sent.TradingFee != q.TradingFee}
	t.Logf("%s slot %d time %d: in %d, out %d, fees trading %d protocol %d referral %d",
		sig, slot, ts, q.AmountIn, q.AmountOut, q.TradingFee, q.ProtocolFee, q.ReferralFee)
	if l.moved {
		t.Logf("clock moved the quote: sent in %d out %d trading fee %d", sent.AmountIn, sent.AmountOut, sent.TradingFee)
	}
	checkSwap(t, swapCheck{
		cfg: cfg, sell: sell, mode: mode, amount: amount, limit: limit, referral: referral != nil, q: l,
		poolBefore: s, poolAfter: after.PoolState,
		before: before, after: e.balancesOf(t, m, s.BaseVault, s.QuoteVault, referral),
	})
	return l
}

// limitOf is the swap limit a quote gives: minimum out, or maximum in for exact-out.
func limitOf(q client.SwapQuoteResult, mode quote.SwapMode) uint64 {
	if mode == quote.ExactOut {
		return q.MaximumAmountIn
	}
	return q.MinimumAmountOut
}

// balances are the token amounts a swap moves.
type balances struct {
	traderBase, traderQuote, vaultBase, vaultQuote, referral uint64
}

// balancesOf reads the trader's and vaults' balances, and the referral account's if set.
func (e *env) balancesOf(t *testing.T, m market, baseVault, quoteVault solana.PublicKey, referral *solana.PublicKey) balances {
	t.Helper()
	b := balances{
		traderBase:  e.balanceOrZero(t, ataFor(t, e.trader.PublicKey(), m.baseMint, m.baseProgram)),
		traderQuote: e.balanceOrZero(t, ataFor(t, e.trader.PublicKey(), solana.WrappedSol, solana.TokenProgramID)),
		vaultBase:   e.balance(t, baseVault),
		vaultQuote:  e.balance(t, quoteVault),
	}
	if referral != nil {
		b.referral = e.balance(t, *referral)
	}
	return b
}

// swapCheck is one landed swap: its inputs, the landed quote, and state before and after.
type swapCheck struct {
	cfg                   *dbc.PoolConfig
	sell                  bool
	mode                  quote.SwapMode
	amount, limit         uint64
	referral              bool
	q                     landed
	poolBefore, poolAfter dbc.PoolState
	before, after         balances
}

// checkSwap checks every balance, reserve, fee counter and the sqrt price against the quote.
func checkSwap(t *testing.T, c swapCheck) {
	t.Helper()
	q, s, now, b0, b1 := c.q, c.poolBefore, c.poolAfter, c.before, c.after
	// state/fee.rs get_fee_mode: a buy takes the fee from the quote input (QuoteToken) or
	// the base output (OutputToken); a sell always takes it from the quote output.
	feeOnInput := !c.sell && c.cfg.CollectFeeMode == collectQuoteToken
	feeOnBase := !c.sell && c.cfg.CollectFeeMode == collectOutputToken
	fees := q.TradingFee + q.ProtocolFee + q.ReferralFee
	if c.sell {
		checkEqual(t, "base spent", b0.traderBase-b1.traderBase, q.AmountIn)
		checkEqual(t, "SOL received", b1.traderQuote-b0.traderQuote, q.AmountOut)
		checkEqual(t, "base vault in", b1.vaultBase-b0.vaultBase, q.AmountIn)
		checkEqual(t, "quote vault out", b0.vaultQuote-b1.vaultQuote, q.AmountOut+q.ReferralFee)
	} else {
		// Swap wraps Amount (or Limit for exact-out) and the pool takes AmountIn of it.
		wrapped := c.amount
		if c.mode == quote.ExactOut {
			wrapped = c.limit
		}
		refIn, refOut := uint64(0), q.ReferralFee
		if feeOnInput {
			refIn, refOut = q.ReferralFee, 0
		}
		checkEqual(t, "base received", b1.traderBase-b0.traderBase, q.AmountOut)
		checkEqual(t, "SOL left after swap", b1.traderQuote-b0.traderQuote, wrapped-q.AmountIn)
		checkEqual(t, "quote vault in", b1.vaultQuote-b0.vaultQuote, q.AmountIn-refIn)
		checkEqual(t, "base vault out", b0.vaultBase-b1.vaultBase, q.AmountOut+refOut)
	}

	// state/virtual_pool.rs apply_swap_result: reserves move by the fee-excluded amounts.
	resIn, resOut := q.AmountIn, q.AmountOut+fees
	if feeOnInput {
		resIn, resOut = q.AmountIn-fees, q.AmountOut
	}
	wantBase, wantQuote := s.BaseReserve-resOut, s.QuoteReserve+resIn
	if c.sell {
		wantBase, wantQuote = s.BaseReserve+resIn, s.QuoteReserve-resOut
	}
	checkEqual(t, "base reserve", now.BaseReserve, wantBase)
	checkEqual(t, "quote reserve", now.QuoteReserve, wantQuote)

	trading, protocol, split := now.Metrics.TotalTradingQuoteFee-s.Metrics.TotalTradingQuoteFee,
		now.Metrics.TotalProtocolQuoteFee-s.Metrics.TotalProtocolQuoteFee,
		now.PartnerQuoteFee+now.CreatorQuoteFee-s.PartnerQuoteFee-s.CreatorQuoteFee
	other := now.Metrics.TotalTradingBaseFee - s.Metrics.TotalTradingBaseFee
	if feeOnBase {
		trading, protocol, split = now.Metrics.TotalTradingBaseFee-s.Metrics.TotalTradingBaseFee,
			now.Metrics.TotalProtocolBaseFee-s.Metrics.TotalProtocolBaseFee,
			now.PartnerBaseFee+now.CreatorBaseFee-s.PartnerBaseFee-s.CreatorBaseFee
		other = now.Metrics.TotalTradingQuoteFee - s.Metrics.TotalTradingQuoteFee
	}
	checkEqual(t, "trading fee", trading, q.TradingFee)
	checkEqual(t, "partner + creator fee", split, q.TradingFee)
	checkEqual(t, "protocol fee", protocol, q.ProtocolFee)
	checkEqual(t, "trading fee in the other token", other, 0)
	if c.referral {
		checkEqual(t, "referral fee received", b1.referral-b0.referral, q.ReferralFee)
	} else {
		checkEqual(t, "referral fee", q.ReferralFee, 0)
	}
	if got := now.SqrtPrice.BigInt(); got.Cmp(q.NextSqrtPrice) != 0 {
		t.Errorf("sqrt price = %s, quote %s", got, q.NextSqrtPrice)
	}
	// The program stamps the dynamic fee with its clock when the price crosses a bin.
	if v := now.VolatilityTracker; v.LastUpdateTimestamp != s.VolatilityTracker.LastUpdateTimestamp {
		checkEqual(t, "dynamic fee timestamp = block time", v.LastUpdateTimestamp, q.timestamp)
	}
}

// quoteOn quotes a swap on pool, read beforehand, at the given clock.
func (e *env) quoteOn(m market, pool *dbc.VirtualPool, cfg *dbc.PoolConfig, sell bool, mode quote.SwapMode, amount uint64, referral bool, slot, ts uint64) (client.SwapQuoteResult, error) {
	return e.c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress: m.config,
		SwapQuoteParams: quote.SwapQuoteParams{
			Pool: pool, Config: cfg, SwapBaseForQuote: sell, SwapMode: mode, Amount: amount,
			HasReferral: referral, CurrentSlot: slot, CurrentTimestamp: ts,
		},
	})
}

// mustQuote is quoteOn that fails the test on an error.
func (e *env) mustQuote(t *testing.T, m market, pool *dbc.VirtualPool, cfg *dbc.PoolConfig, sell bool, mode quote.SwapMode, amount uint64, referral bool, slot, ts uint64) client.SwapQuoteResult {
	t.Helper()
	q, err := e.quoteOn(m, pool, cfg, sell, mode, amount, referral, slot, ts)
	if err != nil {
		t.Fatalf("quote at slot %d time %d: %v", slot, ts, err)
	}
	return q
}

// landedClock returns the slot and block time of a confirmed transaction.
func (e *env) landedClock(ctx context.Context, t *testing.T, sig solana.Signature) (uint64, uint64) {
	t.Helper()
	var version uint64
	opts := &rpc.GetTransactionOpts{Commitment: rpc.CommitmentConfirmed, MaxSupportedTransactionVersion: &version}
	// The RPC can lag the confirmation it just reported, so retry briefly.
	for range 25 {
		tx, err := e.v.RPC.GetTransaction(ctx, sig, opts)
		if err == nil && tx.BlockTime != nil {
			return tx.Slot, uint64(*tx.BlockTime)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("transaction %s: no slot and block time after 5 s", sig)
	return 0, 0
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

// clock returns the latest confirmed slot and its block time.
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

// newConfig creates a SOL-quoted config with params through the client.
func (e *env) newConfig(ctx context.Context, t *testing.T, params dbc.ConfigParameters) solana.PublicKey {
	t.Helper()
	config := solana.NewWallet()
	ix, err := e.c.CreateConfig(ctx, client.CreateConfigParams{
		Config: config.PublicKey(), FeeClaimer: e.partner.PublicKey(), LeftoverReceiver: e.partner.PublicKey(),
		QuoteMint: solana.WrappedSol, Payer: e.trader.PublicKey(), Parameters: params,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, []solana.Instruction{ix}, e.trader, config.PrivateKey)
	return config.PublicKey()
}

// newTokenAccount creates owner's associated token account for mint and returns its address.
func (e *env) newTokenAccount(t *testing.T, owner, mint, tokenProgram solana.PublicKey) solana.PublicKey {
	t.Helper()
	ix := associatedtokenaccount.NewCreateIdempotentInstructionBuilder().
		SetPayer(e.trader.PublicKey()).SetWallet(owner).SetMint(mint).SetTokenProgram(tokenProgram).Build()
	e.send(t, []solana.Instruction{ix}, e.trader)
	return ataFor(t, owner, mint, tokenProgram)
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
