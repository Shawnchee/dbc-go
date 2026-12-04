//go:build integration

package e2e

import (
	"context"
	"math/big"
	"strconv"
	"testing"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	associatedtokenaccount "github.com/gagliardetto/solana-go/programs/associated-token-account"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/programs/token"
	"github.com/gagliardetto/solana-go/rpc"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/helpers"
	"github.com/MeteoraAg/dbc-go/instructions"
	"github.com/MeteoraAg/dbc-go/internal/testvalidator"
	"github.com/MeteoraAg/dbc-go/quote"
)

// TestCreatePoolAndSwap creates a SOL-quoted pool, quotes a 0.1 SOL buy, swaps, and checks
// the result on chain equals the quote.
func TestCreatePoolAndSwap(t *testing.T) {
	v := testvalidator.Start(t)
	ctx := context.Background()
	payer := v.Payer
	quoteMint := solana.WrappedSol

	// No hand-written create_config builder exists, so use the generated one and fix its data.
	config := solana.NewWallet()
	params := testConfigParameters()
	built, err := dbc.NewCreateConfig2InstructionBuilder().
		SetConfigParameters(params).
		SetConfigAccount(config.PublicKey()).
		SetFeeClaimerAccount(payer.PublicKey()).
		SetLeftoverReceiverAccount(payer.PublicKey()).
		SetQuoteMintAccount(quoteMint).
		SetPayerAccount(payer.PublicKey()).
		SetSystemProgramAccount(solana.SystemProgramID).
		SetEventAuthorityAccount(helpers.DeriveEventAuthorityPDA()).
		SetProgramAccount(dbc.ProgramID).
		ValidateAndBuild()
	if err != nil {
		t.Fatalf("build create_config2: %v", err)
	}
	createConfig, err := withCorrectConfigData(built, params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Send(ctx, []solana.Instruction{createConfig}, payer, config.PrivateKey); err != nil {
		t.Fatalf("create config: %v", err)
	}

	// The program creates the base mint at this new keypair's address.
	baseMint := solana.NewWallet()
	pool := helpers.DeriveDbcPoolPDA(quoteMint, baseMint.PublicKey(), config.PublicKey())
	baseVault := helpers.DeriveTokenVaultPDA(pool, baseMint.PublicKey())
	quoteVault := helpers.DeriveTokenVaultPDA(pool, quoteMint)
	createPool := instructions.InitializeVirtualPoolWithSplToken(
		config.PublicKey(), payer.PublicKey(), baseMint.PublicKey(), quoteMint,
		pool, baseVault, quoteVault, helpers.DeriveMintMetadataPDA(baseMint.PublicKey()),
		payer.PublicKey(), "Test Token", "TEST", "https://example.com/test.json",
	)
	if _, err := v.Send(ctx, []solana.Instruction{createPool}, payer, baseMint.PrivateKey); err != nil {
		t.Fatalf("create pool: %v", err)
	}

	// Wrap exactly amountIn lamports as wSOL, then buy.
	const amountIn = uint64(100_000_000) // 0.1 SOL
	wsolATA, _, err := solana.FindAssociatedTokenAddress(payer.PublicKey(), quoteMint)
	if err != nil {
		t.Fatal(err)
	}
	baseATA, _, err := solana.FindAssociatedTokenAddress(payer.PublicKey(), baseMint.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	baseVaultBefore := tokenBalance(t, v, baseVault)
	quoteVaultBefore := tokenBalance(t, v, quoteVault)
	poolBefore := readPool(t, v, pool)

	// The quote takes the clock the swap will see; the latest confirmed slot is close enough
	// here because this config's fee does not change over time.
	slot, err := v.RPC.GetSlot(ctx, rpc.CommitmentConfirmed)
	if err != nil {
		t.Fatal(err)
	}
	blockTime, err := v.RPC.GetBlockTime(ctx, slot)
	if err != nil || blockTime == nil {
		t.Fatalf("block time of slot %d: %v", slot, err)
	}
	q, err := quote.SwapQuote(quote.SwapQuoteParams{
		Pool:             &poolBefore,
		Config:           readConfig(t, v, config.PublicKey()),
		SwapMode:         quote.ExactIn,
		Amount:           amountIn,
		CurrentSlot:      slot,
		CurrentTimestamp: uint64(*blockTime),
	})
	if err != nil {
		t.Fatalf("quote: %v", err)
	}

	swapIxs := []solana.Instruction{
		associatedtokenaccount.NewCreateInstruction(payer.PublicKey(), payer.PublicKey(), quoteMint).Build(),
		system.NewTransferInstruction(amountIn, payer.PublicKey(), wsolATA).Build(),
		token.NewSyncNativeInstruction(wsolATA).Build(),
		associatedtokenaccount.NewCreateInstruction(payer.PublicKey(), payer.PublicKey(), baseMint.PublicKey()).Build(),
		// The DBC program ID in the referral slot means "no referral".
		instructions.Swap(
			config.PublicKey(), pool, wsolATA, baseATA, baseVault, quoteVault,
			baseMint.PublicKey(), quoteMint, payer.PublicKey(), dbc.ProgramID,
			amountIn, q.MinimumAmountOut, // zero slippage: the swap fails if it gives less than quoted
		),
	}
	sig, err := v.Send(ctx, swapIxs, payer)
	if err != nil {
		t.Fatalf("swap: %v", err)
	}
	baseOut := tokenBalance(t, v, baseATA)
	t.Logf("swap %s: paid %d lamports, received %d base units", sig, amountIn, baseOut)

	// Every quoted number must match what the program did.
	after := readPool(t, v, pool).PoolState
	before := poolBefore.PoolState
	checkEqual(t, "base received", baseOut, q.AmountOut)
	checkEqual(t, "base vault decrease", baseVaultBefore-tokenBalance(t, v, baseVault), q.AmountOut)
	checkEqual(t, "quote vault increase", tokenBalance(t, v, quoteVault)-quoteVaultBefore, q.AmountIn)
	checkEqual(t, "buyer wSOL left", tokenBalance(t, v, wsolATA), amountIn-q.AmountIn)
	checkEqual(t, "trading fee", after.Metrics.TotalTradingQuoteFee-before.Metrics.TotalTradingQuoteFee, q.TradingFee)
	checkEqual(t, "protocol fee", after.Metrics.TotalProtocolQuoteFee-before.Metrics.TotalProtocolQuoteFee, q.ProtocolFee)
	checkEqual(t, "referral fee", q.ReferralFee, 0)
	if got := after.SqrtPrice.BigInt(); got.Cmp(q.NextSqrtPrice) != 0 {
		t.Errorf("sqrt price = %s, quote %s", got, q.NextSqrtPrice)
	}
}

func checkEqual(t *testing.T, what string, got, want uint64) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %d, quote %d", what, got, want)
	}
}

// readConfig fetches and decodes a PoolConfig account with the generated decoder.
func readConfig(t *testing.T, v *testvalidator.Validator, config solana.PublicKey) *dbc.PoolConfig {
	t.Helper()
	acc, err := v.RPC.GetAccountInfoWithOpts(context.Background(), config, &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentConfirmed})
	if err != nil {
		t.Fatalf("get config %s: %v", config, err)
	}
	var out dbc.PoolConfig
	if err := bin.NewBorshDecoder(acc.Value.Data.GetBinary()).Decode(&out); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	return &out
}

// readPool fetches and decodes a VirtualPool account with the generated decoder.
func readPool(t *testing.T, v *testvalidator.Validator, pool solana.PublicKey) dbc.VirtualPool {
	t.Helper()
	acc, err := v.RPC.GetAccountInfoWithOpts(context.Background(), pool, &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentConfirmed})
	if err != nil {
		t.Fatalf("get pool %s: %v", pool, err)
	}
	var out dbc.VirtualPool
	if err := bin.NewBorshDecoder(acc.Value.Data.GetBinary()).Decode(&out); err != nil {
		t.Fatalf("decode pool: %v", err)
	}
	return out
}

// testConfigParameters mirrors the program repo's full_flow_with_sol config:
// 0.25% fee, 16-point curve, migrates to DAMM v2 at 5 SOL.
func testConfigParameters() dbc.ConfigParameters {
	minSqrtPrice := big.NewInt(4295048016)
	maxSqrtPrice, _ := new(big.Int).SetString("79226673521066979257578248091", 10)
	u64Max := new(big.Int).SetUint64(^uint64(0))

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
		PoolFees: dbc.PoolFeeParameters{
			BaseFee: dbc.BaseFeeParameters{CliffFeeNumerator: 2_500_000}, // 0.25% of 1e9
		},
		CollectFeeMode:          0, // fees in the quote token
		MigrationOption:         1, // DAMM v2
		ActivationType:          0, // slot
		TokenType:               0, // SPL Token
		TokenDecimal:            6,
		MigrationQuoteThreshold: 5_000_000_000, // 5 SOL
		PartnerPermanentLockedLiquidityPercentage: 95,
		CreatorPermanentLockedLiquidityPercentage: 5,
		SqrtStartPrice: toUint128(new(big.Int).Lsh(minSqrtPrice, 32)),
		Curve:          curve,
	}
}

// toUint128 converts a non-negative big.Int below 2^128 to a Borsh u128.
func toUint128(x *big.Int) bin.Uint128 {
	lo := new(big.Int).And(x, new(big.Int).SetUint64(^uint64(0)))
	return bin.Uint128{Lo: lo.Uint64(), Hi: new(big.Int).Rsh(x, 64).Uint64()}
}

// tokenBalance returns the raw token amount held by a token account.
func tokenBalance(t *testing.T, v *testvalidator.Validator, account solana.PublicKey) uint64 {
	t.Helper()
	res, err := v.RPC.GetTokenAccountBalance(context.Background(), account, rpc.CommitmentConfirmed)
	if err != nil {
		t.Fatalf("token balance of %s: %v", account, err)
	}
	n, err := strconv.ParseUint(res.Value.Amount, 10, 64)
	if err != nil {
		t.Fatalf("parse token balance %q: %v", res.Value.Amount, err)
	}
	return n
}
