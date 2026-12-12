import type { MarketplaceModel } from '@/api/marketplace.types'

// marketplaceRelativeCost.ts compares public token quotes within one visible
// marketplace group. Its fixed basket uses eighty percent ordinary text input
// and twenty percent text output at the resolved public standard-tier base prices,
// without applying extra Max or time modifiers. Context intervals have no single
// representative rate, so those cards
// stay outside the comparison along with incomplete quotes and other billing
// units. Provider costs never enter this calculation.
//
// The lowest positive basket in the whole group supplies the comparison base;
// search and pagination do not select a different base. Resolved zero baskets
// retain their distinct label without becoming the denominator. Stable ratio
// thresholds label the comparison Low, Medium or High, while the capped bar
// describes only this basket and cannot promise the cost of a real request.

// MarketplaceRelativeCost carries the group-relative basket and its display level.
export interface MarketplaceRelativeCost {
  readonly ratio: number // Multiples of the group's lowest positive basket.
  readonly fillPercent: number // Bar fill capped at one hundred percent.
  readonly level: 'free' | 'low' | 'medium' | 'high' // Fixed basket comparison band.
}

// These ratio thresholds govern both labels and the bar independently of the
// number of models, their order, or which cards the current search displays.
const LOW_COST_MAX_RATIO = 2
const MEDIUM_COST_MAX_RATIO = 5

// buildMarketplaceRelativeCosts compares the complete public catalog of one group.
// Callers pass group-adjusted prices before applying search or page filters, so
// the same model retains its comparison while the user browses. Fewer than two
// comparable cards return no indicators. Missing or interval-dependent prices
// remain unavailable, and effective zero text prices represent only a free base
// basket, including resolver defaults for unconfigured ordinary text buckets.
// Raw-authored price presence is unavailable here. Standard-tier base prices
// exclude cache, media and extra modifiers;
// catalog adjustments already present in the quote remain untouched. The UI
// must disclose those limits beside the indicator.
export function buildMarketplaceRelativeCosts(
  models: readonly Pick<MarketplaceModel, 'id' | 'pricing'>[],
): ReadonlyMap<string, MarketplaceRelativeCost> {
  const priced = models.flatMap((model) => {
    const pricing = model.pricing
    if (
      pricing.pricing_mode !== 'token' ||
      pricing.price_status !== 'priced' ||
      pricing.context_intervals?.length
    )
      return []
    const input = pricing.input_price_per_token
    const output = pricing.output_price_per_token
    if (
      typeof input !== 'number' ||
      typeof output !== 'number' ||
      !Number.isFinite(input) ||
      !Number.isFinite(output) ||
      input < 0 ||
      output < 0
    )
      return []
    // A fixed text basket compares models without guessing the user's next workload.
    return [{ id: model.id, cost: input * 0.8 + output * 0.2 }]
  })
  if (priced.length < 2) return new Map()

  const paidCosts = priced.map((entry) => entry.cost).filter((cost) => cost > 0)
  const baseline = paidCosts.length > 0 ? Math.min(...paidCosts) : null
  const result = new Map<string, MarketplaceRelativeCost>()
  for (const entry of priced) {
    if (entry.cost === 0) {
      result.set(entry.id, { ratio: 0, fillPercent: 0, level: 'free' })
      continue
    }
    if (baseline === null) continue
    const ratio = entry.cost / baseline
    if (!Number.isFinite(ratio)) continue
    result.set(entry.id, {
      ratio,
      // Saturating the bar preserves layout; the tooltip retains the actual ratio.
      fillPercent: Math.min(100, (ratio / MEDIUM_COST_MAX_RATIO) * 100),
      level: atMostRatioBoundary(ratio, LOW_COST_MAX_RATIO)
        ? 'low'
        : atMostRatioBoundary(ratio, MEDIUM_COST_MAX_RATIO)
          ? 'medium'
          : 'high',
    })
  }
  return result
}

// atMostRatioBoundary absorbs a few floating-point steps from the fixed basket's
// multiply, add and divide operations. It only stabilizes inclusive display bands;
// the original ratio and meaningfully higher quotes remain unchanged.
function atMostRatioBoundary(ratio: number, boundary: number): boolean {
  return ratio <= boundary + Number.EPSILON * boundary * 4
}
