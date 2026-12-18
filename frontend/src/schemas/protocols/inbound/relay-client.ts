import { z } from 'zod';

// Every native relay reads it from settings (internal/tuic/driver.go); the server lowercases and defaults it.
export const RelayLogLevelSchema = z.string().optional();

// AnyTLS, NaiveProxy, Juicity and Snell share one client: a UUID in `id` and a password.
const RelayClientObject = z.object({
  id: z.string().optional(),
  password: z.string().default(''),
  email: z.string().min(1),
  limitIp: z.number().int().min(0).default(0),
  totalGB: z.number().int().min(0).default(0),
  expiryTime: z.number().int().default(0),
  enable: z.boolean().default(true),
  tgId: z
    .union([z.number(), z.string()])
    .transform((v) => Number(v) || 0)
    .default(0),
  subId: z.string().default(''),
  comment: z.string().default(''),
  reset: z.number().int().min(0).default(0),
  created_at: z.number().int().optional(),
  updated_at: z.number().int().optional(),
});

// The server reads `uuid` before `id` (internal/tuic/driver.go), so a hand-written row keeps its UUID.
export const RelayClientSchema = z.preprocess((value) => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return value;
  const { uuid, ...client } = value as Record<string, unknown>;
  return typeof uuid === 'string' && uuid.trim() !== '' ? { ...client, id: uuid } : client;
}, RelayClientObject);
export type RelayClient = z.infer<typeof RelayClientSchema>;
