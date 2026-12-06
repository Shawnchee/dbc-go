//go:build integration

package client_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/big"
	"testing"
	"time"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	associatedtokenaccount "github.com/gagliardetto/solana-go/programs/associated-token-account"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/programs/token"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/MeteoraAg/dbc-go/client"
	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/helpers"
	"github.com/MeteoraAg/dbc-go/internal/testvalidator"
	"github.com/MeteoraAg/dbc-go/quote"
)

// TestSwapMatrix checks swap == quote on chain for each fee setup a new config can have:
// fees in the output token, both fee schedulers at several points, the dynamic fee, and the
// minimum fee for a swap in the pool's creation transaction. Each setup has its own config
// and pool, so a failure does not stop the others.
//
// Fee settings, periods and swap amounts are ours unless a source is named; each passes
// the program's create_config validation at 0.2.2.
func TestSwapMatrix(t *testing.T) {
	v := testvalidator.Start(t)
	c, err := client.NewDbcClient(v.URL)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{v: v, c: c, trader: v.Payer, partner: newFunded(t, v), creator: newFunded(t, v)}
	ctx := context.Background()
	for _, s := range []struct {
		name string
		run  func(context.Context, *testing.T)
	}{
		{"OutputTokenFees", e.outputTokenFees},
		{"LandedClockSlot", func(ctx context.Context, t *testing.T) { e.landedClockMatters(ctx, t, activationSlot) }},
		{"LandedClockTimestamp", func(ctx context.Context, t *testing.T) { e.landedClockMatters(ctx, t, activationTimestamp) }},
		{"FeeSchedulerLinear", e.feeSchedulerLinear},
		{"FeeSchedulerExponential", e.feeSchedulerExponential},
		{"DynamicFee", e.dynamicFee},
		{"FirstSwapWithMinFee", e.firstSwapWithMinFee},
	} {
		t.Run(s.name, func(t *testing.T) { s.run(ctx, t) })
	}
}

// Activation types (utils/activation_handler.rs) and base fee modes (state/config.rs BaseFeeMode).
const (
	activationSlot      = 0
	activationTimestamp = 1

	feeSchedulerLinear      = 0
	feeSchedulerExponential = 1
	baseFeeRateLimiter      = 2
)

// outputTokenFees runs every swap mode both ways, then a referral swap both ways, on a 1%
// flat-fee config that takes buy fees from the base output instead of the quote input.
func (e *env) outputTokenFees(ctx context.Context, t *testing.T) {
	p := testConfigParameters()
	p.CollectFeeMode = collectOutputToken
	m := e.createPoolOn(ctx, t, e.newConfig(ctx, t, p))

	for _, sell := range []bool{false, true} {
		amounts := []uint64{10_000_000, 5_000_000, 2_000_000}
		if sell {
			amounts = []uint64{4_000_000, 2_000_000, 1_000_000}
		}
		for i, mode := range []quote.SwapMode{quote.ExactIn, quote.PartialFill, quote.ExactOut} {
			e.swapOn(ctx, t, m, sell, mode, amounts[i], nil)
		}
	}
	// The referral fee is paid in the fee token: base on a buy, quote on a sell.
	referrer := solana.NewWallet().PublicKey()
	refBase := e.newTokenAccount(t, referrer, m.baseMint, m.baseProgram)
	refQuote := e.newTokenAccount(t, referrer, solana.WrappedSol, solana.TokenProgramID)
	for _, s := range []struct {
		sell   bool
		amount uint64
		ref    solana.PublicKey
	}{{false, 10_000_000, refBase}, {true, 4_000_000, refQuote}} {
		if q := e.swapOn(ctx, t, m, s.sell, quote.ExactIn, s.amount, &s.ref); q.ReferralFee == 0 {
			t.Errorf("sell=%v: referral fee is 0", s.sell)
		}
	}
	pool, _ := e.readOn(ctx, t, m)
	if s := pool.PoolState; s.Metrics.TotalTradingBaseFee == 0 || s.Metrics.TotalTradingQuoteFee == 0 {
		t.Errorf("trading fees base %d, quote %d; want both nonzero", s.Metrics.TotalTradingBaseFee, s.Metrics.TotalTradingQuoteFee)
	}
}

// landedClockMatters uses a linear fee scheduler whose fee drops every slot or second, so
// the clock usually moves between the first quote and landing. A test that compared the
// chain with the first quote would fail here.
func (e *env) landedClockMatters(ctx context.Context, t *testing.T, activationType uint8) {
	p := testConfigParameters()
	p.ActivationType = activationType
	p.PoolFees.BaseFee = dbc.BaseFeeParameters{
		CliffFeeNumerator: schedulerCliff, FirstFactor: 150, SecondFactor: 1, ThirdFactor: 500_000,
		BaseFeeMode: feeSchedulerLinear,
	}
	m := e.createPoolOn(ctx, t, e.newConfig(ctx, t, p))
	// Five swaps, then more (up to 15) until one lands at a later point than it was quoted:
	// slots tick every 400 ms, but a swap can land in the second it was quoted in.
	moved, n := 0, 0
	for ; n < 15 && (n < 5 || moved == 0); n++ {
		sell, amount := n%2 == 1, uint64(10_000_000)
		if sell {
			amount = 4_000_000
		}
		if e.swapOn(ctx, t, m, sell, quote.ExactIn, amount, nil).moved {
			moved++
		}
	}
	t.Logf("%d of %d quotes moved between sending and landing", moved, n)
	if moved == 0 {
		t.Error("no quote moved; the landed clock was not tested")
	}
}

// Fee scheduler test settings (ours, within base_fee/fee_scheduler.rs validate): 10% cliff,
// 3 periods, ending at 1% (linear) or 3.43% (exponential), above MIN_FEE_NUMERATOR 0.25%.
const (
	schedulerCliff   = 100_000_000
	schedulerPeriods = 3
)

// feeSchedulerLinear checks a slot-activated linear scheduler in period 0, mid-schedule
// and past the last period.
func (e *env) feeSchedulerLinear(ctx context.Context, t *testing.T) {
	const freq = 20 // slots
	p := testConfigParameters()
	p.ActivationType = activationSlot
	p.PoolFees.BaseFee = dbc.BaseFeeParameters{
		CliffFeeNumerator: schedulerCliff, FirstFactor: schedulerPeriods, SecondFactor: freq, ThirdFactor: 30_000_000,
		BaseFeeMode: feeSchedulerLinear,
	}
	m := e.createPoolOn(ctx, t, e.newConfig(ctx, t, p))
	e.scheduleSwaps(ctx, t, m, activationSlot, freq, []quote.SwapMode{quote.ExactIn, quote.ExactOut, quote.PartialFill})
}

// feeSchedulerExponential checks a timestamp-activated exponential scheduler in period 0,
// mid-schedule and past the last period.
func (e *env) feeSchedulerExponential(ctx context.Context, t *testing.T) {
	const freq = 10 // seconds
	p := testConfigParameters()
	p.ActivationType = activationTimestamp
	p.PoolFees.BaseFee = dbc.BaseFeeParameters{
		CliffFeeNumerator: schedulerCliff, FirstFactor: schedulerPeriods, SecondFactor: freq, ThirdFactor: 3000, // 30% less each period
		BaseFeeMode: feeSchedulerExponential,
	}
	m := e.createPoolOn(ctx, t, e.newConfig(ctx, t, p))
	e.scheduleSwaps(ctx, t, m, activationTimestamp, freq, []quote.SwapMode{quote.PartialFill, quote.ExactIn, quote.ExactOut})
}

// scheduleSwaps swaps at the start of period 0, of period 1, and two periods after the end,
// buying, selling, then buying, and checks each landed in that window and paid a lower fee.
// A pool's schedule starts when it is created (ix_initialize_virtual_pool_with_spl_token.rs).
func (e *env) scheduleSwaps(ctx context.Context, t *testing.T, m market, activationType uint8, freq uint64, modes []quote.SwapMode) {
	pool, _ := e.readOn(ctx, t, m)
	act := pool.PoolState.ActivationPoint
	windows := []struct {
		name     string
		from     uint64
		min, max uint64 // allowed periods
	}{
		{"period 0", act, 0, 0},
		{"mid-schedule", act + freq, 1, schedulerPeriods - 1},
		// Past the last period, so the program's clamp to number_of_period decides the fee.
		{"past the end", act + (schedulerPeriods+2)*freq, schedulerPeriods + 1, ^uint64(0)},
	}
	prevRate := 2.0
	for i, w := range windows {
		e.waitUntil(ctx, t, activationType, w.from)
		sell := i == 1
		amount := uint64(10_000_000)
		if sell || modes[i] == quote.ExactOut {
			amount = 2_000_000
		}
		l := e.swapOn(ctx, t, m, sell, modes[i], amount, nil)
		point := l.slot
		if activationType == activationTimestamp {
			point = l.timestamp
		}
		if period := (point - act) / freq; period < w.min || period > w.max {
			t.Fatalf("%s: swap landed in period %d, want %d..%d; the validator was too slow", w.name, period, w.min, w.max)
		}
		rate := feeRate(l.SwapQuoteResult, !sell)
		t.Logf("%s: point %d, fee rate %.4f", w.name, point, rate)
		if rate >= prevRate {
			t.Errorf("%s: fee rate %.4f, want below %.4f", w.name, rate, prevRate)
		}
		prevRate = rate
	}
}

// dynamicFee builds volatility with three quick buys, then sells after the filter period,
// when the program moves the references. Each swap's variable fee uses the volatility the
// swap before it left (state/virtual_pool.rs), so the first buy pays the base fee only.
func (e *env) dynamicFee(ctx context.Context, t *testing.T) {
	// Filter, decay and reduction are the TypeScript SDK defaults (constants.ts); bin step is
	// the only value DynamicFeeParameters validate allows; max volatility and fee control are
	// ours, the cap low enough for the third buy to reach it.
	const filter, reduction, maxVolatility = 10, 5000, 2_000_000
	p := testConfigParameters()
	p.ActivationType = activationTimestamp
	p.PoolFees.DynamicFee = &dbc.DynamicFeeParameters{
		BinStep: 1, BinStepU128: bin.Uint128{Lo: 1844674407370955},
		FilterPeriod: filter, DecayPeriod: 120, ReductionFactor: reduction,
		MaxVolatilityAccumulator: maxVolatility, VariableFeeControl: 100_000,
	}
	m := e.createPoolOn(ctx, t, e.newConfig(ctx, t, p))
	var rates []float64
	var volatility []*big.Int
	var times []uint64
	for range 3 {
		l := e.swapOn(ctx, t, m, false, quote.ExactIn, 10_000_000, nil)
		pool, _ := e.readOn(ctx, t, m)
		rates = append(rates, feeRate(l.SwapQuoteResult, true))
		times = append(times, l.timestamp)
		volatility = append(volatility, pool.PoolState.VolatilityTracker.VolatilityAccumulator.BigInt())
	}
	t.Logf("fee rates %.5f, volatility %v, times %v", rates, volatility, times)
	if times[2]-times[0] >= filter {
		t.Fatalf("buys took %d s, not inside the %d s filter period; the validator was too slow", times[2]-times[0], filter)
	}
	if !(rates[0] < rates[1] && rates[1] < rates[2]) || volatility[0].Cmp(volatility[1]) >= 0 || volatility[1].Cmp(volatility[2]) >= 0 {
		t.Error("volatility and fee did not rise with each consecutive buy")
	}
	if volatility[2].Cmp(big.NewInt(maxVolatility)) != 0 {
		t.Errorf("volatility %s after the third buy, want the cap %d", volatility[2], maxVolatility)
	}

	before, _ := e.readOn(ctx, t, m)
	b := before.PoolState
	e.waitUntil(ctx, t, activationTimestamp, b.VolatilityTracker.LastUpdateTimestamp+filter)
	e.swapOn(ctx, t, m, true, quote.ExactOut, 2_000_000, nil)
	// state/fee.rs update_references: after the filter period the reference price resets
	// and the reference volatility keeps reduction_factor of the accumulator.
	after, _ := e.readOn(ctx, t, m)
	v := after.PoolState.VolatilityTracker
	if v.SqrtPriceReference != b.SqrtPrice {
		t.Errorf("sqrt price reference = %s, want the pre-swap price %s", v.SqrtPriceReference.BigInt(), b.SqrtPrice.BigInt())
	}
	want := new(big.Int).Mul(b.VolatilityTracker.VolatilityAccumulator.BigInt(), big.NewInt(reduction))
	if want.Div(want, big.NewInt(10_000)); v.VolatilityReference.BigInt().Cmp(want) != 0 {
		t.Errorf("volatility reference = %s, want %s", v.VolatilityReference.BigInt(), want)
	}
	e.swapOn(ctx, t, m, true, quote.PartialFill, 2_000_000, nil)
}

// firstSwapWithMinFee checks the minimum first-swap fee on a config with
// enable_first_swap_with_min_fee. The program grants it only to a swap in the pool's
// creation transaction that passes the instructions sysvar and no referral
// (process_swap.rs validate_contain_initialize_pool_ix_and_no_cpi); any payer qualifies.
func (e *env) firstSwapWithMinFee(ctx context.Context, t *testing.T) {
	p := testConfigParameters()
	p.ActivationType = activationSlot
	p.EnableFirstSwapWithMinFee = true
	p.PoolFees.BaseFee = dbc.BaseFeeParameters{
		CliffFeeNumerator: schedulerCliff, FirstFactor: schedulerPeriods, SecondFactor: 1000, ThirdFactor: 30_000_000,
		BaseFeeMode: feeSchedulerLinear,
	}
	config := e.newConfig(ctx, t, p)
	cfg, err := e.c.GetPoolConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	// Each buy pays the 1% minimum, not the 10% cliff of period 0.
	for _, s := range []struct {
		mode   quote.SwapMode
		amount uint64
	}{{quote.ExactIn, 10_000_000}, {quote.PartialFill, 10_000_000}, {quote.ExactOut, 5_000_000}} {
		if r := feeRate(e.swapInCreationTx(ctx, t, config, cfg, s.mode, s.amount, true, nil).SwapQuoteResult, true); r > 0.0101 {
			t.Errorf("mode %d: fee rate %.4f, want the 1%% minimum", s.mode, r)
		}
	}
	// Without the sysvar, or with a referral, the same swap pays the cliff.
	ref := e.newTokenAccount(t, solana.NewWallet().PublicKey(), solana.WrappedSol, solana.TokenProgramID)
	for _, c := range []struct {
		name     string
		sysvar   bool
		referral *solana.PublicKey
	}{{"no sysvar", false, nil}, {"referral", true, &ref}} {
		if r := feeRate(e.swapInCreationTx(ctx, t, config, cfg, quote.ExactIn, 10_000_000, c.sysvar, c.referral).SwapQuoteResult, true); r < 0.09 {
			t.Errorf("%s: fee rate %.4f, want the 10%% cliff", c.name, r)
		}
	}
	// A pool's first swap in a later transaction pays the cliff, though client.Swap passes the sysvar.
	m := e.createPoolOn(ctx, t, config)
	if r := feeRate(e.swapOn(ctx, t, m, false, quote.ExactIn, 10_000_000, nil).SwapQuoteResult, true); r < 0.09 {
		t.Errorf("later first swap: fee rate %.4f, want the 10%% cliff", r)
	}
	// For an existing pool client.Swap builds what swapInCreationTx sends, sysvar included.
	ixs, err := e.c.Swap(ctx, client.SwapParams{Pool: m.pool, Config: m.config, Owner: e.trader.PublicKey(), Amount: 10_000_000, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := sameInstructions(ixs, e.buyIxs(t, m, quote.ExactIn, 10_000_000, 1, nil, true)); err != nil {
		t.Errorf("client.Swap differs from the creation-transaction swap: %v", err)
	}
}

// swapInCreationTx creates a pool and buys on it in one transaction, with the swap built as
// client.Swap would (client.Swap reads the pool, so it cannot). The quote's first-swap flag is
// sysvar: the transaction holds the initialize instruction, and the quote applies the referral
// rule itself. Checks are those of swapOn, from the pool state the simulated creation leaves.
func (e *env) swapInCreationTx(ctx context.Context, t *testing.T, config solana.PublicKey, cfg *dbc.PoolConfig, mode quote.SwapMode, amount uint64, sysvar bool, referral *solana.PublicKey) landed {
	t.Helper()
	m, create, mintKey := e.createPoolIxs(ctx, t, config)
	pool, vaultBase, vaultQuote := e.simulatePool(ctx, t, create, m)
	s := &pool.PoolState
	slot, ts := e.clock(ctx, t)
	sent := e.firstSwapQuote(t, m, pool, cfg, mode, amount, slot, ts, sysvar, referral != nil)
	limit := limitOf(sent, mode)
	before := balances{
		traderQuote: e.balanceOrZero(t, ataFor(t, e.trader.PublicKey(), solana.WrappedSol, solana.TokenProgramID)),
		vaultBase:   vaultBase, vaultQuote: vaultQuote,
	}
	if referral != nil {
		before.referral = e.balance(t, *referral)
	}
	sig := e.send(t, append(create, e.buyIxs(t, m, mode, amount, limit, referral, sysvar)...), e.trader, mintKey, e.creator)
	slot, ts = e.landedClock(ctx, t, sig)
	// The pool was created in this transaction, so its schedule starts at this slot.
	s.ActivationPoint = slot
	q := e.firstSwapQuote(t, m, pool, cfg, mode, amount, slot, ts, sysvar, referral != nil)
	t.Logf("%s slot %d mode %d sysvar %v referral %v: in %d, out %d, trading fee %d",
		sig, slot, mode, sysvar, referral != nil, q.AmountIn, q.AmountOut, q.TradingFee)
	after, _ := e.readOn(ctx, t, m)
	checkEqual(t, "has swap", uint64(after.PoolState.HasSwap), 1)
	l := landed{SwapQuoteResult: q, slot: slot, timestamp: ts}
	checkSwap(t, swapCheck{
		cfg: cfg, mode: mode, amount: amount, limit: limit, referral: referral != nil, q: l,
		poolBefore: *s, poolAfter: after.PoolState,
		before: before, after: e.balancesOf(t, m, s.BaseVault, s.QuoteVault, referral),
	})
	return l
}

// feeRate is the fee's share of the input (fee on input) or of the output before fees.
func feeRate(q client.SwapQuoteResult, onInput bool) float64 {
	fees := float64(q.TradingFee + q.ProtocolFee + q.ReferralFee)
	if onInput {
		return fees / float64(q.AmountIn)
	}
	return fees / (float64(q.AmountOut) + fees)
}

// waitUntil polls until the chain's slot (activation type 0) or block time (1) reaches point.
func (e *env) waitUntil(ctx context.Context, t *testing.T, activationType uint8, point uint64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		slot, ts := e.clock(ctx, t)
		cur := slot
		if activationType == activationTimestamp {
			cur = ts
		}
		if cur >= point {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("clock did not reach %d", point)
}

// createPoolIxs returns CreatePool's instructions for a new SPL base mint, without sending
// them, and the base mint's keypair, which must sign.
func (e *env) createPoolIxs(ctx context.Context, t *testing.T, config solana.PublicKey) (market, []solana.Instruction, solana.PrivateKey) {
	t.Helper()
	baseMint := solana.NewWallet()
	ixs, err := e.c.CreatePool(ctx, client.CreatePoolParams{
		Config: config, BaseMint: baseMint.PublicKey(), Creator: e.creator.PublicKey(), Payer: e.trader.PublicKey(),
		Name: "First Swap", Symbol: "FST", URI: "https://example.com/fst.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	return market{
		config: config, pool: helpers.DeriveDbcPoolPDA(solana.WrappedSol, baseMint.PublicKey(), config),
		baseMint: baseMint.PublicKey(), baseProgram: solana.TokenProgramID,
	}, ixs, baseMint.PrivateKey
}

// simulatePool simulates the pool creation instructions and returns the new pool and its
// vault balances as the program wrote them: the state a swap in the same transaction starts from.
func (e *env) simulatePool(ctx context.Context, t *testing.T, create []solana.Instruction, m market) (*dbc.VirtualPool, uint64, uint64) {
	t.Helper()
	tx, err := solana.NewTransaction(create, solana.Hash{}, solana.TransactionPayer(e.trader.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	// Signatures are not checked, so the empty slots only need to be the right count.
	tx.Signatures = make([]solana.Signature, tx.Message.Header.NumRequiredSignatures)
	// The vault addresses are PDAs of the pool, so they can be requested before it exists.
	var vp dbc.VirtualPool
	addrs := []solana.PublicKey{m.pool, helpers.DeriveTokenVaultPDA(m.pool, m.baseMint), helpers.DeriveTokenVaultPDA(m.pool, solana.WrappedSol)}
	res, err := e.v.RPC.SimulateTransactionWithOpts(ctx, tx, &rpc.SimulateTransactionOpts{
		Commitment: rpc.CommitmentConfirmed, ReplaceRecentBlockhash: true,
		Accounts: &rpc.SimulateTransactionAccountsOpts{Encoding: solana.EncodingBase64, Addresses: addrs},
	})
	if err != nil {
		t.Fatal(err)
	}
	accs := res.Value.Accounts
	if res.Value.Err != nil || len(accs) != 3 || accs[0] == nil || accs[1] == nil || accs[2] == nil {
		t.Fatalf("simulate pool creation: err %v, logs %v", res.Value.Err, res.Value.Logs)
	}
	if err := bin.NewBorshDecoder(accs[0].Data.GetBinary()).Decode(&vp); err != nil {
		t.Fatal(err)
	}
	if !vp.PoolState.BaseVault.Equals(addrs[1]) || !vp.PoolState.QuoteVault.Equals(addrs[2]) {
		t.Fatal("simulated pool has other vaults")
	}
	// SPL token account: mint (32), owner (32), then the amount as a little-endian u64.
	amount := func(a *rpc.Account) uint64 { return binary.LittleEndian.Uint64(a.Data.GetBinary()[64:72]) }
	return &vp, amount(accs[1]), amount(accs[2])
}

// firstSwapQuote quotes a buy on a pool created in the same transaction, from its state then.
func (e *env) firstSwapQuote(t *testing.T, m market, pool *dbc.VirtualPool, cfg *dbc.PoolConfig, mode quote.SwapMode, amount, slot, ts uint64, eligible, referral bool) client.SwapQuoteResult {
	t.Helper()
	q, err := e.c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress: m.config,
		SwapQuoteParams: quote.SwapQuoteParams{
			Pool: pool, Config: cfg, SwapMode: mode, Amount: amount, HasReferral: referral,
			CurrentSlot: slot, CurrentTimestamp: ts, EligibleForFirstSwapWithMinFee: eligible,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// buyIxs builds the buy client.Swap would, for a pool that may not exist yet, with or
// without the instructions sysvar.
func (e *env) buyIxs(t *testing.T, m market, mode quote.SwapMode, amount, limit uint64, referral *solana.PublicKey, sysvar bool) []solana.Instruction {
	t.Helper()
	owner := e.trader.PublicKey()
	baseATA := ataFor(t, owner, m.baseMint, m.baseProgram)
	wsolATA := ataFor(t, owner, solana.WrappedSol, solana.TokenProgramID)
	createATA := func(mint, program solana.PublicKey) solana.Instruction {
		return associatedtokenaccount.NewCreateIdempotentInstructionBuilder().
			SetPayer(owner).SetWallet(owner).SetMint(mint).SetTokenProgram(program).Build()
	}
	wrap := amount
	if mode == quote.ExactOut {
		wrap = limit
	}
	b := dbc.NewSwap2InstructionBuilder().
		SetParams(dbc.SwapParameters2{Amount0: amount, Amount1: limit, SwapMode: uint8(mode)}).
		SetPoolAuthorityAccount(helpers.DerivePoolAuthorityPDA()).
		SetConfigAccount(m.config).
		SetPoolAccount(m.pool).
		SetInputTokenAccountAccount(wsolATA).
		SetOutputTokenAccountAccount(baseATA).
		SetBaseVaultAccount(helpers.DeriveTokenVaultPDA(m.pool, m.baseMint)).
		SetQuoteVaultAccount(helpers.DeriveTokenVaultPDA(m.pool, solana.WrappedSol)).
		SetBaseMintAccount(m.baseMint).
		SetQuoteMintAccount(solana.WrappedSol).
		SetPayerAccount(owner).
		SetTokenBaseProgramAccount(m.baseProgram).
		SetTokenQuoteProgramAccount(solana.TokenProgramID).
		SetEventAuthorityAccount(helpers.DeriveEventAuthorityPDA()).
		SetProgramAccount(dbc.ProgramID)
	if referral != nil {
		b.SetReferralTokenAccountAccount(*referral)
	}
	if sysvar {
		b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(solana.SysVarInstructionsPubkey))
	}
	swap, err := b.ValidateAndBuild()
	if err != nil {
		t.Fatal(err)
	}
	return []solana.Instruction{
		createATA(m.baseMint, m.baseProgram),
		createATA(solana.WrappedSol, solana.TokenProgramID),
		system.NewTransferInstruction(wrap, owner, wsolATA).Build(),
		token.NewSyncNativeInstruction(wsolATA).Build(),
		swap,
	}
}

// sameInstructions reports the first difference in program, accounts or data.
func sameInstructions(got, want []solana.Instruction) error {
	if len(got) != len(want) {
		return fmt.Errorf("%d instructions, want %d", len(got), len(want))
	}
	for i := range got {
		gd, err := got[i].Data()
		if err != nil {
			return err
		}
		wd, err := want[i].Data()
		if err != nil {
			return err
		}
		if !got[i].ProgramID().Equals(want[i].ProgramID()) || string(gd) != string(wd) {
			return fmt.Errorf("instruction %d: program or data differs", i)
		}
		ga, wa := got[i].Accounts(), want[i].Accounts()
		if len(ga) != len(wa) {
			return fmt.Errorf("instruction %d: %d accounts, want %d", i, len(ga), len(wa))
		}
		for j := range ga {
			if *ga[j] != *wa[j] {
				return fmt.Errorf("instruction %d account %d: %+v, want %+v", i, j, *ga[j], *wa[j])
			}
		}
	}
	return nil
}
