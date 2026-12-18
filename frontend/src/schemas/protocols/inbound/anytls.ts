import { z } from 'zod';

import { RelayClientSchema, RelayLogLevelSchema } from './relay-client';

const NON_NEGATIVE_INT = /^\d+$/;
// Clients write frame and padding lengths as uint16 (internal/anytls maxFrameData).
const MAX_FRAME_DATA = 0xffff;

function isPaddingSizeRange(part: string): boolean {
  const bounds = part.split('-');
  if (bounds.length !== 2 || !bounds.every((bound) => NON_NEGATIVE_INT.test(bound))) return false;
  const [minimum, maximum] = bounds.map(Number);
  return maximum >= minimum && maximum <= MAX_FRAME_DATA;
}

// Mirrors internal/anytls/padding.go parsePaddingScheme; an empty scheme selects the default.
export function isAnytlsPaddingScheme(text: string): boolean {
  const scheme = text.replaceAll('\r\n', '\n').trim();
  if (scheme === '') return true;
  // A valid scheme is ASCII, so its length is the byte count the server sends in one frame.
  if (scheme.length > MAX_FRAME_DATA) return false;
  let hasStop = false;
  for (const line of scheme.split('\n')) {
    const separator = line.indexOf('=');
    if (separator < 0) return false;
    const key = line.slice(0, separator);
    const value = line.slice(separator + 1);
    if (key === 'stop') {
      if (!NON_NEGATIVE_INT.test(value)) return false;
      hasStop = true;
      continue;
    }
    if (!NON_NEGATIVE_INT.test(key)) return false;
    if (!value.split(',').every((part) => part === 'c' || isPaddingSizeRange(part))) return false;
  }
  return hasStop;
}

export const AnytlsPaddingSchemeSchema = z
  .string()
  .default('')
  .refine(isAnytlsPaddingScheme, 'pages.xray.anytls.paddingSchemeInvalid');

export const AnytlsInboundSettingsSchema = z.object({
  paddingScheme: AnytlsPaddingSchemeSchema,
  log_level: RelayLogLevelSchema,
  clients: z.array(RelayClientSchema).default([]),
});
export type AnytlsInboundSettings = z.infer<typeof AnytlsInboundSettingsSchema>;
