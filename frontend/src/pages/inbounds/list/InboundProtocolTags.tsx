import type { ReactElement } from 'react';
import { Tag } from 'antd';

import {
  readStreamHints,
  networkLabel,
  networkL4,
  shadowsocksNetworkLabel,
  tunnelNetworkLabel,
  mixedNetworkLabel,
} from './helpers';
import type { DBInboundRecord } from './types';

// The protocol, transport and security tags shared by the desktop column and the mobile info modal.
export function InboundProtocolTags({ record }: { record: DBInboundRecord }) {
  const tags: ReactElement[] = [
    <Tag key="p" color="purple">
      {record.protocol}
    </Tag>,
  ];
  if (
    record.isWireguard ||
    record.isAmneziawg ||
    record.isHysteria ||
    record.isTuic ||
    record.isJuicity
  ) {
    tags.push(
      <Tag key="n" color="green">
        UDP
      </Tag>,
    );
  } else if (record.isNativeRelayTcp) {
    const stream = readStreamHints(record.streamSettings);
    tags.push(
      <Tag key="n" color="green">
        TCP
      </Tag>,
    );
    if (stream.isTls)
      tags.push(
        <Tag key="tls" color="blue">
          TLS
        </Tag>,
      );
    if (stream.isReality)
      tags.push(
        <Tag key="reality" color="blue">
          Reality
        </Tag>,
      );
  } else if (record.isSS) {
    const stream = readStreamHints(record.streamSettings);
    tags.push(
      <Tag key="n" color="green">
        {shadowsocksNetworkLabel(record.settings)}
      </Tag>,
    );
    if (stream.isTls)
      tags.push(
        <Tag key="tls" color="blue">
          TLS
        </Tag>,
      );
  } else if (record.isTunnel) {
    tags.push(
      <Tag key="n" color="green">
        {tunnelNetworkLabel(record.settings)}
      </Tag>,
    );
  } else if (record.isMixed) {
    tags.push(
      <Tag key="n" color="green">
        {mixedNetworkLabel(record.settings)}
      </Tag>,
    );
  } else if (record.isVMess || record.isVLess || record.isTrojan) {
    const stream = readStreamHints(record.streamSettings);
    tags.push(
      <Tag key="n" color="green">
        {networkLabel(stream.network)}
      </Tag>,
    );
    const l4 = networkL4(stream.network);
    if (l4)
      tags.push(
        <Tag key="l4" color="green">
          {l4}
        </Tag>,
      );
    if (stream.isTls)
      tags.push(
        <Tag key="tls" color="blue">
          TLS
        </Tag>,
      );
    if (stream.isReality)
      tags.push(
        <Tag key="reality" color="blue">
          Reality
        </Tag>,
      );
  }
  return <>{tags}</>;
}
