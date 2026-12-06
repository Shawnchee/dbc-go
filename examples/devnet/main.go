// Command devnet creates a DBC config and pool on devnet, quotes a buy and swaps.
//
//	RPC_URL=https://api.devnet.solana.com KEYPAIR_PATH=~/.config/solana/id.json go run ./examples/devnet
//
// The keypair pays for everything and needs about 0.1 devnet SOL.
package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"math/big"
	"os"
	"time"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	"github.com/MeteoraAg/dbc-go/client"
	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/helpers"
	"github.com/MeteoraAg/dbc-go/quote"
)

func main() {
	rpcURL, keypairPath := os.Getenv("RPC_URL"), os.Getenv("KEYPAIR_PATH")
	if rpcURL == "" || keypairPath == "" {
		log.Fatal("set RPC_URL and KEYPAIR_PATH")
	}
	payer, err := solana.PrivateKeyFromSolanaKeygenFile(keypairPath)
	if err != nil {
		log.Fatalf("load keypair: %v", err)
	}
	c, err := client.NewDbcClient(rpcURL)
	if err != nil {
		log.Fatal(err)
	}
	r := rpc.New(rpcURL)
	ctx := context.Background()
	me := payer.PublicKey()

	// 1. Config: SOL quote, 1% flat fee, migrates to DAMM v2 at 5 SOL.
	config := solana.NewWallet()
	ix, err := c.CreateConfig(ctx, client.CreateConfigParams{
		Config:           config.PublicKey(),
		FeeClaimer:       me,
		LeftoverReceiver: me,
		QuoteMint:        solana.WrappedSol,
		Payer:            me,
		Parameters:       configParameters(),
	})
	if err != nil {
		log.Fatal(err)
	}
	send(ctx, r, "create config", []solana.Instruction{ix}, payer, config.PrivateKey)
	fmt.Println("config:", config.PublicKey())

	// 2. Pool with a new SPL base mint.
	baseMint := solana.NewWallet()
	ixs, err := c.CreatePool(ctx, client.CreatePoolParams{
		Config:   config.PublicKey(),
		BaseMint: baseMint.PublicKey(),
		Creator:  me,
		Payer:    me,
		Name:     "Go SDK Example",
		Symbol:   "GOSDK",
		URI:      "https://example.com/gosdk.json",
	})
	if err != nil {
		log.Fatal(err)
	}
	send(ctx, r, "create pool", ixs, payer, baseMint.PrivateKey)
	pool := helpers.DeriveDbcPoolPDA(solana.WrappedSol, baseMint.PublicKey(), config.PublicKey())
	fmt.Println("pool:", pool)

	// 3. Quote a 0.01 SOL buy with 1% slippage. The quote needs the clock, not an RPC call.
	poolState, err := c.GetPool(ctx, pool)
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := c.GetPoolConfig(ctx, config.PublicKey())
	if err != nil {
		log.Fatal(err)
	}
	slot, err := r.GetSlot(ctx, rpc.CommitmentConfirmed)
	if err != nil {
		log.Fatal(err)
	}
	const amountIn = 10_000_000 // lamports
	q, err := c.SwapQuote(client.SwapQuoteParams{
		ConfigAddress: config.PublicKey(),
		SwapQuoteParams: quote.SwapQuoteParams{
			Pool:        poolState,
			Config:      cfg,
			SwapMode:    quote.ExactIn,
			Amount:      amountIn,
			SlippageBps: 100,
			CurrentSlot: slot,
			// this config activates by slot and has no time-based fee, so wall time is enough
			CurrentTimestamp: uint64(time.Now().Unix()),
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("quote: in %d lamports, out %d base, min out %d, trading fee %d, protocol fee %d\n",
		q.AmountIn, q.AmountOut, q.MinimumAmountOut, q.TradingFee, q.ProtocolFee)

	// 4. Swap with the quote's minimum as the limit.
	ixs, err = c.Swap(ctx, client.SwapParams{
		Pool:     pool,
		Config:   config.PublicKey(),
		Owner:    me,
		SwapMode: quote.ExactIn,
		Amount:   amountIn,
		Limit:    q.MinimumAmountOut,
	})
	if err != nil {
		log.Fatal(err)
	}
	send(ctx, r, "swap", ixs, payer)
}

// configParameters is a SOL-quoted config: 1% flat fee split 70/30 between partner and
// creator, fees in SOL, 16-point curve, DAMM v2 migration at 5 SOL.
func configParameters() dbc.ConfigParameters {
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

// send signs ixs with the first signer as fee payer, sends them, waits for finalized and
// prints the signature. Finalized, so the next step's reads see the result on any RPC node.
func send(ctx context.Context, r *rpc.Client, what string, ixs []solana.Instruction, signers ...solana.PrivateKey) {
	bh, err := r.GetLatestBlockhash(ctx, rpc.CommitmentConfirmed)
	if err != nil {
		log.Fatalf("%s: blockhash: %v", what, err)
	}
	tx, err := solana.NewTransaction(ixs, bh.Value.Blockhash, solana.TransactionPayer(signers[0].PublicKey()))
	if err != nil {
		log.Fatalf("%s: build: %v", what, err)
	}
	if _, err := tx.Sign(func(key solana.PublicKey) *solana.PrivateKey {
		for i := range signers {
			if signers[i].PublicKey().Equals(key) {
				return &signers[i]
			}
		}
		return nil
	}); err != nil {
		log.Fatalf("%s: sign: %v", what, err)
	}
	sig, err := r.SendTransactionWithOpts(ctx, tx, rpc.TransactionOpts{PreflightCommitment: rpc.CommitmentConfirmed})
	if err != nil {
		log.Fatalf("%s: send: %v", what, err)
	}
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		res, err := r.GetSignatureStatuses(ctx, false, sig)
		if err != nil || len(res.Value) != 1 || res.Value[0] == nil {
			continue
		}
		if res.Value[0].Err != nil {
			log.Fatalf("%s: %s failed: %v", what, sig, res.Value[0].Err)
		}
		if res.Value[0].ConfirmationStatus == rpc.ConfirmationStatusFinalized {
			fmt.Printf("%s: %s\n", what, sig)
			return
		}
	}
	log.Fatalf("%s: %s not finalized after 60s", what, sig)
}
