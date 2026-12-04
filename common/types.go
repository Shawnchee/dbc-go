package common

import (
	"github.com/gagliardetto/solana-go"
	"lukechampine.com/uint128"
)

// Rounding selects the rounding direction for the curve math in package math.
type Rounding int

const (
	// Up rounds results up.
	Up Rounding = iota
	// Down rounds results down.
	Down
)

// BaseFeeConfig is the original base fee layout inside PoolConfig. Its fields have since been
// renamed by meaning: first, second and third factor and base fee mode, which depend on the mode.
//
// Deprecated: Use the generated dynamic_bonding_curve.BaseFeeConfig.
type BaseFeeConfig struct {
	CliffFeeNumerator uint64
	PeriodFrequency   uint64
	ReductionFactor   uint64
	NumberOfPeriod    uint16
	FeeSchedulerMode  uint8
	Padding0          [5]uint8
}

// DynamicFeeConfig is the original dynamic fee layout inside PoolConfig.
//
// Deprecated: Use the generated dynamic_bonding_curve.DynamicFeeConfig.
type DynamicFeeConfig struct {
	Initialized              uint8
	Padding                  [7]uint8
	MaxVolatilityAccumulator uint32
	VariableFeeControl       uint32
	BinStep                  uint16
	FilterPeriod             uint16
	DecayPeriod              uint16
	ReductionFactor          uint16
	Padding2                 [8]uint8
	BinStepU128              uint128.Uint128
}

// PoolFeesConfig is the original fee layout inside PoolConfig.
//
// Deprecated: Use the generated dynamic_bonding_curve.PoolFeesConfig.
type PoolFeesConfig struct {
	BaseFee    BaseFeeConfig
	DynamicFee DynamicFeeConfig
	Padding0   [5]uint64
	Padding1   [6]uint8
	// ProtocolFeePercent is no longer stored; it reads padding.
	//
	// Deprecated: The program takes a fixed 20% of the trading fee (constants.rs PROTOCOL_FEE_PERCENT).
	ProtocolFeePercent uint8
	// ReferralFeePercent is no longer stored; it reads padding.
	//
	// Deprecated: The program gives referrers a fixed 20% of the protocol fee (constants.rs HOST_FEE_PERCENT).
	ReferralFeePercent uint8
}

// LiquidityDistributionConfig is one original curve point.
//
// Deprecated: Use the generated dynamic_bonding_curve.LiquidityDistributionConfig.
type LiquidityDistributionConfig struct {
	SqrtPrice uint128.Uint128
	Liquidity uint128.Uint128
}

// LockedVestingConfig is the original locked vesting layout.
//
// Deprecated: Use the generated dynamic_bonding_curve.LockedVestingConfig.
type LockedVestingConfig struct {
	AmountPerPeriod                uint64
	CliffDurationFromMigrationTime uint64
	Frequency                      uint64
	NumberOfPeriod                 uint64
	CliffUnlockAmount              uint64
	Padding                        uint64
}

// PoolConfig is the original June 2025 config struct. Fields added since sit in its padding,
// and some fields have been renamed, such as the liquidity percentages.
//
// Deprecated: Use the generated dynamic_bonding_curve.PoolConfig.
type PoolConfig struct {
	QuoteMint                   solana.PublicKey
	FeeClaimer                  solana.PublicKey
	LeftoverReceiver            solana.PublicKey
	PoolFees                    PoolFeesConfig
	CollectFeeMode              uint8
	MigrationOption             uint8
	ActivationType              uint8
	TokenDecimal                uint8
	Version                     uint8
	TokenType                   uint8
	QuoteTokenFlag              uint8
	PartnerLockedLpPercentage   uint8
	PartnerLpPercentage         uint8
	CreatorLockedLpPercentage   uint8
	CreatorLpPercentage         uint8
	MigrationFeeOption          uint8
	FixedTokenSupplyFlag        uint8
	CreatorTradingFeePercentage uint8
	Padding0                    [2]uint8
	Padding1                    [8]uint8
	SwapBaseAmount              uint64
	MigrationQuoteThreshold     uint64
	MigrationBaseThreshold      uint64
	MigrationSqrtPrice          uint128.Uint128
	LockedVestingConfig         LockedVestingConfig
	PreMigrationTokenSupply     uint64
	PostMigrationTokenSupply    uint64
	Padding2                    [2]uint128.Uint128
	SqrtStartPrice              uint128.Uint128
	Curve                       [20]LiquidityDistributionConfig
}

// VolatilityTracker is the original dynamic fee state inside Pool.
//
// Deprecated: Use the generated dynamic_bonding_curve.VolatilityTracker.
type VolatilityTracker struct {
	LastUpdateTimestamp   uint64
	Padding               [8]uint8
	SqrtPriceReference    uint128.Uint128
	VolatilityAccumulator uint128.Uint128
	VolatilityReference   uint128.Uint128
}

// PoolMetrics is the original fee totals inside Pool.
//
// Deprecated: Use the generated dynamic_bonding_curve.PoolMetrics.
type PoolMetrics struct {
	TotalProtocolBaseFee  uint64
	TotalProtocolQuoteFee uint64
	TotalTradingBaseFee   uint64
	TotalTradingQuoteFee  uint64
}

// Pool is the original June 2025 pool struct. Fields added since sit in its padding.
//
// Deprecated: Use the generated dynamic_bonding_curve.VirtualPool.
type Pool struct {
	VolatilityTracker          VolatilityTracker
	Config                     solana.PublicKey
	Creator                    solana.PublicKey
	BaseMint                   solana.PublicKey
	BaseVault                  solana.PublicKey
	QuoteVault                 solana.PublicKey
	BaseReserve                uint64
	QuoteReserve               uint64
	ProtocolBaseFee            uint64
	ProtocolQuoteFee           uint64
	PartnerBaseFee             uint64
	PartnerQuoteFee            uint64
	SqrtPrice                  uint128.Uint128
	ActivationPoint            uint64
	PoolType                   uint8
	IsMigrated                 uint8
	IsPartnerWithdrawSurplus   uint8
	IsProtocolWithdrawSurplus  uint8
	MigrationProgress          uint8
	IsWithdrawLeftover         uint8
	IsCreatorWithdrawSurplus   uint8
	MigrationFeeWithdrawStatus uint8
	Metrics                    PoolMetrics
	FinishCurveTimestamp       uint64
	CreatorBaseFee             uint64
	CreatorQuoteFee            uint64
	Padding1                   [7]uint64
}

// PoolFeeMetrics is a pool's unclaimed partner and creator fees and its total trading fees.
type PoolFeeMetrics struct {
	Current struct {
		PartnerBaseFee  uint64
		PartnerQuoteFee uint64
		CreatorBaseFee  uint64
		CreatorQuoteFee uint64
	}
	Total struct {
		TotalTradingBaseFee  uint64
		TotalTradingQuoteFee uint64
	}
}
