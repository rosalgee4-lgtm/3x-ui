import { describe, expect, it } from 'vitest';
import { screen } from '@testing-library/react';

import InboundStatsModal from '@/pages/inbounds/list/InboundStatsModal';
import { DBInbound } from '@/models/dbinbound';

import { renderWithProviders } from './test-utils';

function protocolTags(protocol: string, security: string): string[] {
  const record = new DBInbound({
    id: 9,
    port: 443,
    listen: '',
    protocol,
    remark: protocol,
    enable: true,
    settings: { clients: [] },
    streamSettings: { network: 'tcp', security },
    sniffing: {},
  });
  renderWithProviders(
    <InboundStatsModal
      open
      record={record}
      hasActiveNode={false}
      nodesById={new Map()}
      clientCount={{}}
      inboundSpeed={{}}
      trafficDiff={0}
      expireDiff={0}
      onClose={() => {}}
    />,
  );
  const row = screen.getByText('Protocol').closest('.stat-row') as HTMLElement;
  return Array.from(row.querySelectorAll('.ant-tag')).map((tag) => tag.textContent ?? '');
}

// The mobile info modal shows the same transport and security tags as the desktop column.
describe('InboundStatsModal protocol tags', () => {
  it.each([
    ['anytls', 'reality', ['anytls', 'TCP', 'Reality']],
    ['naive', 'tls', ['naive', 'TCP', 'TLS']],
    ['snell', 'none', ['snell', 'TCP']],
    ['juicity', 'tls', ['juicity', 'UDP']],
    ['tuic', 'none', ['tuic', 'UDP']],
    ['amneziawg', 'none', ['amneziawg', 'UDP']],
  ])('tags a %s inbound on %s', (protocol, security, tags) => {
    expect(protocolTags(protocol, security)).toEqual(tags);
  });
});
