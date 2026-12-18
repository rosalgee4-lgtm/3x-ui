import { describe, expect, it } from 'vitest';

import { InboundFormSchema } from '@/schemas/forms/inbound-form';
import { formValuesToWirePayload, rawInboundToFormValues } from '@/lib/xray/inbound-form-adapter';
import { inboundFromDb } from '@/lib/xray/inbound-from-db';
import { RelayClientSchema } from '@/schemas/protocols/inbound';

const fileCert = { certificateFile: '/cert/server.pem', keyFile: '/cert/server.key' };
const tlsStream = (certificates: unknown[]) => ({
  network: 'tcp',
  tcpSettings: {},
  security: 'tls',
  tlsSettings: { certificates },
});
const realityStream = (extra: Record<string, unknown> = {}) => ({
  network: 'tcp',
  tcpSettings: {},
  security: 'reality',
  realitySettings: {
    target: 'example.com:443',
    privateKey: 'private-key',
    serverNames: ['example.com'],
    ...extra,
  },
});

const relayInbounds: [string, Record<string, unknown>, Record<string, unknown>][] = [
  ['anytls', { paddingScheme: '' }, tlsStream([fileCert])],
  ['naive', {}, tlsStream([fileCert])],
  ['juicity', { congestionControl: 'bbr' }, tlsStream([fileCert])],
  [
    'snell',
    { version: 4, obfs: '', obfsHost: '', udp: true },
    { network: 'tcp', tcpSettings: {}, security: 'none' },
  ],
];

function parseRelay(
  protocol: string,
  settings: Record<string, unknown>,
  streamSettings: Record<string, unknown>,
  enable = true,
) {
  return InboundFormSchema.safeParse({
    port: 443,
    enable,
    protocol,
    settings: { clients: [], ...settings },
    streamSettings,
  });
}

function issueMessages(result: ReturnType<typeof parseRelay>) {
  return result.success ? [] : result.error.issues.map((issue) => [issue.path, issue.message]);
}

describe('native relay inbound form', () => {
  it.each(relayInbounds)('keeps the %s log_level through a save', (protocol, settings, stream) => {
    const result = parseRelay(protocol, { ...settings, log_level: 'debug' }, stream);
    expect(issueMessages(result)).toEqual([]);
    if (!result.success) return;
    const payload = formValuesToWirePayload(result.data);
    expect(JSON.parse(payload.settings).log_level).toBe('debug');
  });

  it.each([
    [undefined, 'bbr'],
    ['', 'bbr'],
    [' BBR ', 'bbr'],
    ['CUBIC', 'cubic'],
    ['reno', 'new_reno'],
    ['NEW_RENO', 'new_reno'],
  ])('reads a stored Juicity congestionControl %j as %s', (stored, normalised) => {
    const settings = stored === undefined ? {} : { congestionControl: stored };
    const values = rawInboundToFormValues({
      protocol: 'juicity',
      port: 443,
      settings: JSON.stringify({ clients: [], ...settings }),
      streamSettings: JSON.stringify(tlsStream([fileCert])),
    });
    expect((values.settings as { congestionControl?: string }).congestionControl).toBe(normalised);

    const result = parseRelay('juicity', settings, tlsStream([fileCert]));
    expect(issueMessages(result)).toEqual([]);
    if (!result.success) return;
    expect(JSON.parse(formValuesToWirePayload(result.data).settings).congestionControl).toBe(
      normalised,
    );
  });

  it.each(['anytls', 'naive', 'juicity'])(
    'asks an enabled %s inbound for a certificate it can serve handshakes with',
    (protocol) => {
      const issueOnly = tlsStream([{ ...fileCert, usage: 'issue' }]);
      expect(issueMessages(parseRelay(protocol, {}, issueOnly))).toEqual([
        [
          ['streamSettings', 'tlsSettings', 'certificates'],
          'pages.inbounds.form.relayTlsCertificateRequired',
        ],
      ]);
      expect(issueMessages(parseRelay(protocol, {}, issueOnly, false))).toEqual([]);
      const withServerCert = tlsStream([{ ...fileCert, usage: 'issue' }, fileCert]);
      expect(issueMessages(parseRelay(protocol, {}, withServerCert))).toEqual([]);
    },
  );

  it('keeps an issuing CA enough for an Xray TLS inbound', () => {
    const issueOnly = tlsStream([{ ...fileCert, usage: 'issue' }]);
    expect(issueMessages(parseRelay('trojan', {}, issueOnly))).toEqual([]);
  });

  it('refuses a REALITY master key log on an enabled AnyTLS inbound only', () => {
    const logged = realityStream({ masterKeyLog: '/tmp/keys.log' });
    expect(issueMessages(parseRelay('anytls', {}, logged))).toEqual([
      [
        ['streamSettings', 'realitySettings', 'masterKeyLog'],
        'pages.inbounds.form.relayMasterKeyLogUnsupported',
      ],
    ]);
    expect(issueMessages(parseRelay('anytls', {}, logged, false))).toEqual([]);
    expect(issueMessages(parseRelay('anytls', {}, realityStream({ masterKeyLog: '' })))).toEqual(
      [],
    );
    expect(issueMessages(parseRelay('vless', { decryption: 'none' }, logged))).toEqual([]);
  });

  it('reads a relay client stored with the uuid key, as the server does', () => {
    const uuid = '0b0a7c2e-8d9b-4c3a-9a51-1f1f2f6b8a11';
    expect(RelayClientSchema.parse({ uuid, password: 'p', email: 'a' }).id).toBe(uuid);
    expect(RelayClientSchema.parse({ uuid: '', id: uuid, password: 'p', email: 'a' }).id).toBe(
      uuid,
    );
    const inbound = inboundFromDb({
      protocol: 'juicity',
      port: 443,
      listen: '',
      settings: { congestionControl: 'bbr', clients: [{ uuid, password: 'p', email: 'a' }] },
      streamSettings: tlsStream([fileCert]),
      sniffing: {},
    });
    expect((inbound.settings as { clients: { id?: string }[] }).clients[0].id).toBe(uuid);
  });
});
