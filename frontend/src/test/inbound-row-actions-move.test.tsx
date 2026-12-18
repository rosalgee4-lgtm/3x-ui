import { describe, expect, it } from 'vitest';

import { buildRowActionsMenu } from '@/pages/inbounds/list/RowActions';
import type { DBInboundRecord } from '@/pages/inbounds/list/types';

function menuKeys(protocol: string): unknown[] {
  const record = { id: 1, protocol, settings: {}, streamSettings: {} } as DBInboundRecord;
  const items = buildRowActionsMenu({ record, subEnable: false, t: (k) => k, canMove: true });
  return (items ?? []).map((item) => item?.key);
}

// Mirrors moveSupportsProtocol (internal/web/service/inbound_move_participant.go).
describe('inbound row move action', () => {
  it.each([
    'vless',
    'vmess',
    'trojan',
    'shadowsocks',
    'http',
    'mixed',
    'tunnel',
    'wireguard',
    'hysteria',
    'masque',
    'tun',
  ])('offers a move for %s', (protocol) => {
    expect(menuKeys(protocol)).toContain('move');
  });

  it.each(['anytls', 'naive', 'juicity', 'snell', 'tuic', 'mtproto', 'amneziawg'])(
    'offers no move for the panel-served %s inbound the server refuses to move',
    (protocol) => {
      expect(menuKeys(protocol)).not.toContain('move');
    },
  );
});
