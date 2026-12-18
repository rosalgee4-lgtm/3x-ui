import { nativeRelaySecurities } from '@/lib/xray/protocol-capabilities';
import { TlsStreamSettingsSchema } from '@/schemas/protocols/security/tls';

function defaultCertificate(): Record<string, unknown> {
  return {
    useFile: true,
    certificateFile: '',
    keyFile: '',
    certificate: [],
    key: [],
    ocspStapling: 0,
    oneTimeLoading: false,
    usage: 'encipherment',
    buildChain: false,
  };
}

export function createTlsSettingsWithDefaultCert(network?: string): Record<string, unknown> {
  const tls = TlsStreamSettingsSchema.parse({}) as Record<string, unknown>;
  tls.certificates = [defaultCertificate()];
  const settings =
    tls.settings && typeof tls.settings === 'object' && !Array.isArray(tls.settings)
      ? { ...(tls.settings as Record<string, unknown>) }
      : {};
  settings.fingerprint = 'chrome';
  tls.settings = settings;
  /* WebSocket bootstraps over HTTP/1.1: the schema default ALPN
   * ['h2','http/1.1'] makes the server negotiate h2 (see issue #6782). */
  if (network === 'ws') {
    tls.alpn = ['http/1.1'];
  }
  return tls;
}

// MASQUE serves HTTP/3 over QUIC by default, so it takes Hysteria's QUIC-ready TLS.
export function createMasqueTlsSettingsWithDefaultCert(): Record<string, unknown> {
  return createHysteriaTlsSettingsWithDefaultCert();
}

export function createHysteriaTlsSettingsWithDefaultCert(): Record<string, unknown> {
  const tls = createTlsSettingsWithDefaultCert();
  tls.alpn = ['h3'];

  const settings =
    tls.settings && typeof tls.settings === 'object' && !Array.isArray(tls.settings)
      ? { ...(tls.settings as Record<string, unknown>) }
      : {};
  settings.fingerprint = '';
  tls.settings = settings;

  return tls;
}

// Juicity is QUIC, so it takes the h3 ALPN and no uTLS fingerprint, as Hysteria does.
export function createInboundTlsSettingsWithDefaultCert(
  protocol: string,
  network?: string,
): Record<string, unknown> {
  return protocol === 'juicity'
    ? createHysteriaTlsSettingsWithDefaultCert()
    : createTlsSettingsWithDefaultCert(network);
}

// A new native relay inbound starts on its protocol's first allowed security.
export function createNativeRelayStreamSettings(protocol: string): Record<string, unknown> {
  const security = nativeRelaySecurities(protocol)?.[0] ?? 'none';
  const stream: Record<string, unknown> = { network: 'tcp', security, tcpSettings: {} };
  if (security === 'tls') stream.tlsSettings = createInboundTlsSettingsWithDefaultCert(protocol);
  return stream;
}
