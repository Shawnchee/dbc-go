//go:build integration

package e2e

import (
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// Mirrors of the generated types, adding the bin:"optional" tag the generator
// omits. Without it, option fields lose their Borsh Some/None byte.

type poolFeeParametersWire struct {
	BaseFee    dbc.BaseFeeParameters
	DynamicFee *dbc.DynamicFeeParameters `bin:"optional"`
}

type configParametersWire struct {
	PoolFees                                  poolFeeParametersWire
	CollectFeeMode                            uint8
	MigrationOption                           uint8
	ActivationType                            uint8
	TokenType                                 uint8
	TokenDecimal                              uint8
	PartnerLiquidityPercentage                uint8
	PartnerPermanentLockedLiquidityPercentage uint8
	CreatorLiquidityPercentage                uint8
	CreatorPermanentLockedLiquidityPercentage uint8
	MigrationQuoteThreshold                   uint64
	SqrtStartPrice                            bin.Uint128
	LockedVesting                             dbc.LockedVestingParams
	MigrationFeeOption                        uint8
	TokenSupply                               *dbc.TokenSupplyParams `bin:"optional"`
	CreatorTradingFeePercentage               uint8
	TokenUpdateAuthority                      uint8
	MigrationFee                              dbc.MigrationFee
	MigratedPoolFee                           dbc.MigratedPoolFee
	PoolCreationFee                           uint64
	PartnerLiquidityVestingInfo               dbc.LiquidityVestingInfoParams
	CreatorLiquidityVestingInfo               dbc.LiquidityVestingInfoParams
	MigratedPoolBaseFeeMode                   uint8
	MigratedPoolMarketCapFeeSchedulerParams   dbc.MigratedPoolMarketCapFeeSchedulerParams
	EnableFirstSwapWithMinFee                 bool
	CompoundingFeeBps                         uint16
	Padding                                   [2]uint8
	Curve                                     []dbc.LiquidityDistributionParameters
}

type createConfig2Args struct {
	ConfigParameters      configParametersWire
	TransferFeeParameters *dbc.TransferFeeParameters `bin:"optional"`
}

// withCorrectConfigData re-encodes a built create_config2 with p and no transfer fee.
func withCorrectConfigData(ix solana.Instruction, p dbc.ConfigParameters) (solana.Instruction, error) {
	args := createConfig2Args{ConfigParameters: configParametersWire{
		PoolFees:                   poolFeeParametersWire{BaseFee: p.PoolFees.BaseFee, DynamicFee: p.PoolFees.DynamicFee},
		CollectFeeMode:             p.CollectFeeMode,
		MigrationOption:            p.MigrationOption,
		ActivationType:             p.ActivationType,
		TokenType:                  p.TokenType,
		TokenDecimal:               p.TokenDecimal,
		PartnerLiquidityPercentage: p.PartnerLiquidityPercentage,
		PartnerPermanentLockedLiquidityPercentage: p.PartnerPermanentLockedLiquidityPercentage,
		CreatorLiquidityPercentage:                p.CreatorLiquidityPercentage,
		CreatorPermanentLockedLiquidityPercentage: p.CreatorPermanentLockedLiquidityPercentage,
		MigrationQuoteThreshold:                   p.MigrationQuoteThreshold,
		SqrtStartPrice:                            p.SqrtStartPrice,
		LockedVesting:                             p.LockedVesting,
		MigrationFeeOption:                        p.MigrationFeeOption,
		TokenSupply:                               p.TokenSupply,
		CreatorTradingFeePercentage:               p.CreatorTradingFeePercentage,
		TokenUpdateAuthority:                      p.TokenUpdateAuthority,
		MigrationFee:                              p.MigrationFee,
		MigratedPoolFee:                           p.MigratedPoolFee,
		PoolCreationFee:                           p.PoolCreationFee,
		PartnerLiquidityVestingInfo:               p.PartnerLiquidityVestingInfo,
		CreatorLiquidityVestingInfo:               p.CreatorLiquidityVestingInfo,
		MigratedPoolBaseFeeMode:                   p.MigratedPoolBaseFeeMode,
		MigratedPoolMarketCapFeeSchedulerParams:   p.MigratedPoolMarketCapFeeSchedulerParams,
		EnableFirstSwapWithMinFee:                 p.EnableFirstSwapWithMinFee,
		CompoundingFeeBps:                         p.CompoundingFeeBps,
		Padding:                                   p.Padding,
		Curve:                                     p.Curve,
	}}
	body, err := bin.MarshalBorsh(args)
	if err != nil {
		return nil, fmt.Errorf("encode create_config2 args: %w", err)
	}
	data := append(append([]byte{}, dbc.CreateConfig2Discriminator...), body...)
	return solana.NewInstruction(ix.ProgramID(), ix.Accounts(), data), nil
}
