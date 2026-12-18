import { z } from 'zod';

import { RelayClientSchema, RelayLogLevelSchema } from './relay-client';

const LEGACY_CONGESTION_CONTROL: Record<string, string> = { '': 'bbr', reno: 'new_reno' };

// Mirrors tuic.NormalizeCongestionControl: the server takes any case, an empty value and `reno`.
export function normalizeJuicityCongestionControl(value: unknown): unknown {
  if (typeof value !== 'string') return value;
  const controller = value.trim().toLowerCase();
  return LEGACY_CONGESTION_CONTROL[controller] ?? controller;
}

export const JuicityCongestionControlSchema = z.preprocess(
  normalizeJuicityCongestionControl,
  z.enum(['bbr', 'cubic', 'new_reno']),
);
export type JuicityCongestionControl = z.infer<typeof JuicityCongestionControlSchema>;

export const JuicityInboundSettingsSchema = z.object({
  congestionControl: JuicityCongestionControlSchema.default('bbr'),
  log_level: RelayLogLevelSchema,
  clients: z.array(RelayClientSchema).default([]),
});
export type JuicityInboundSettings = z.infer<typeof JuicityInboundSettingsSchema>;
