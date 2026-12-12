import { describe, expect, it } from 'vitest';

import { buildMarketplaceRelativeCosts } from '../marketplaceRelativeCost';

import type { MarketplaceModel } from '@/api/marketplace.types';

function model(
  id: string,
  pricing: Partial<MarketplaceModel['pricing']>
): Pick<MarketplaceModel, 'id' | 'pricing'> {
  return {
    id,
    pricing: {
      pricing_mode: 'token',
      price_status: 'priced',
      input_price_per_token: 1,
      output_price_per_token: 1,
      ...pricing,
    },
  } as Pick<MarketplaceModel, 'id' | 'pricing'>;
}

describe('buildMarketplaceRelativeCosts', () => {
  it('compares the standard 80/20 basket to the lowest paid token quote', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('baseline', { input_price_per_token: 1, output_price_per_token: 3 }),
      model('double', { input_price_per_token: 2, output_price_per_token: 6 }),
    ]);

    expect(costs.get('baseline')).toEqual({ ratio: 1, fillPercent: 20, isFree: false });
    expect(costs.get('double')).toEqual({ ratio: 2, fillPercent: 40, isFree: false });
  });

  it('keeps explicit free prices distinct from missing prices', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('free', { input_price_per_token: 0, output_price_per_token: 0 }),
      model('paid', { input_price_per_token: 1, output_price_per_token: 1 }),
      model('unknown', { input_price_per_token: undefined }),
      model('image', { pricing_mode: 'image' }),
    ]);

    expect(costs.get('free')?.isFree).toBe(true);
    expect(costs.get('paid')?.ratio).toBe(1);
    expect(costs.has('unknown')).toBe(false);
    expect(costs.has('image')).toBe(false);
  });

  it('does not render an indicator when fewer than two models have comparable prices', () => {
    expect(buildMarketplaceRelativeCosts([model('only-one', {})]).size).toBe(0);
    expect(
      buildMarketplaceRelativeCosts([
        model('priced', {}),
        model('unpriced', { price_status: 'unpriced' }),
      ]).size
    ).toBe(0);
  });

  it('caps the bar without capping the displayed relative ratio', () => {
    const costs = buildMarketplaceRelativeCosts([
      model('baseline', {}),
      model('expensive', { input_price_per_token: 10, output_price_per_token: 10 }),
    ]);

    expect(costs.get('expensive')?.ratio).toBe(10);
    expect(costs.get('expensive')?.fillPercent).toBe(100);
  });
});
