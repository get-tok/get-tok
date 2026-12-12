import type { MarketplaceModel } from '@/api/marketplace.types';

/**
 * Relative model cost compares group-adjusted customer quotes using a stable 80/20 input/output basket.
 * It excludes cache and non-token models, and leaves incomplete or unpriced quotes out rather than
 * interpreting missing amounts as free.
 */
export interface MarketplaceRelativeCost {
  readonly ratio: number;
  readonly fillPercent: number;
  readonly isFree: boolean;
}

/**
 * buildMarketplaceRelativeCosts compares priced token models within one marketplace group.
 * The lowest priced paid model is 1x; explicit zero-price models remain labelled Free.
 * A group with fewer than two comparable models has no indicator because there is no comparison.
 */
export function buildMarketplaceRelativeCosts(
  models: readonly Pick<MarketplaceModel, 'id' | 'pricing'>[]
): ReadonlyMap<string, MarketplaceRelativeCost> {
  const priced = models.flatMap((model) => {
    const pricing = model.pricing;
    if (pricing.pricing_mode !== 'token' || pricing.price_status !== 'priced') return [];
    const input = pricing.input_price_per_token;
    const output = pricing.output_price_per_token;
    if (
      typeof input !== 'number' ||
      typeof output !== 'number' ||
      !Number.isFinite(input) ||
      !Number.isFinite(output) ||
      input < 0 ||
      output < 0
    ) return [];
    return [{ id: model.id, cost: input * 0.8 + output * 0.2 }];
  });
  if (priced.length < 2) return new Map();

  const paidCosts = priced.map((entry) => entry.cost).filter((cost) => cost > 0);
  const baseline = paidCosts.length > 0 ? Math.min(...paidCosts) : null;
  const result = new Map<string, MarketplaceRelativeCost>();
  for (const entry of priced) {
    if (entry.cost === 0) {
      result.set(entry.id, { ratio: 0, fillPercent: 0, isFree: true });
      continue;
    }
    if (baseline === null) continue;
    const ratio = entry.cost / baseline;
    result.set(entry.id, {
      ratio,
      fillPercent: Math.min(100, Math.max(0, (ratio / 5) * 100)),
      isFree: false,
    });
  }
  return result;
}
