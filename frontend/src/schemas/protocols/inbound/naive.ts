import { z } from 'zod';

import { RelayClientSchema, RelayLogLevelSchema } from './relay-client';

export const NaiveInboundSettingsSchema = z.object({
  log_level: RelayLogLevelSchema,
  clients: z.array(RelayClientSchema).default([]),
});
export type NaiveInboundSettings = z.infer<typeof NaiveInboundSettingsSchema>;
