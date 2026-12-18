import { z } from 'zod';

import { RelayClientSchema, RelayLogLevelSchema } from './relay-client';

export const SnellVersionSchema = z.union([z.literal(4), z.literal(5)]);
export type SnellVersion = z.infer<typeof SnellVersionSchema>;

export const SnellObfsSchema = z.enum(['', 'http', 'tls']);
export type SnellObfs = z.infer<typeof SnellObfsSchema>;

export const SnellInboundSettingsSchema = z.object({
  version: SnellVersionSchema.default(4),
  obfs: SnellObfsSchema.default(''),
  // Only read while obfs is set; the server falls back to its own default host when empty.
  obfsHost: z.string().default(''),
  udp: z.boolean().default(true),
  log_level: RelayLogLevelSchema,
  clients: z.array(RelayClientSchema).default([]),
});
export type SnellInboundSettings = z.infer<typeof SnellInboundSettingsSchema>;
