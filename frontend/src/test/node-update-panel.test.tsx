import { ConfigProvider } from 'antd';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import NodesPage from '@/pages/nodes/NodesPage';
import { HttpUtil, Msg } from '@/utils';
import type { NodeRecord } from '@/schemas/node';
import { renderWithProviders } from './test-utils';

const state = vi.hoisted(() => ({ nodes: [] as NodeRecord[] }));

vi.mock('@/api/queries/useNodesQuery', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/queries/useNodesQuery')>()),
  useNodeOverviewQuery: () => ({
    nodes: state.nodes,
    loading: false,
    fetched: true,
    fetchError: '',
    refetch: vi.fn(),
  }),
}));
vi.mock('@/pages/nodes/NodeFormModal', () => ({ default: () => null }));
vi.mock('@/layouts/AppSidebar', () => ({ default: () => null }));

beforeEach(() => {
  state.nodes = [
    {
      id: 7,
      name: 'edge-seven',
      guid: 'seven',
      enable: true,
      status: 'online',
    },
  ];
  vi.spyOn(HttpUtil, 'get').mockResolvedValue(new Msg(true, '', {}));
});
afterEach(() => vi.restoreAllMocks());

describe('node panel update', () => {
  it('offers no dev channel and sends only the node ids', async () => {
    const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({
      success: true,
      msg: '',
      obj: [{ id: 7, name: 'edge-seven', ok: true }],
    });
    renderWithProviders(
      <ConfigProvider theme={{ token: { motion: false } }}>
        <NodesPage />
      </ConfigProvider>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Update Panel' }));
    const dialog = await screen.findByRole('dialog');
    // The fork publishes no dev-latest release, so the dialog must not offer that choice.
    expect(within(dialog).queryByRole('checkbox')).toBeNull();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Update' }));

    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    const [path, body] = post.mock.calls[0] ?? [];
    expect(path).toBe('/panel/api/nodes/updatePanel');
    expect(body).toStrictEqual({ ids: [7] });
  });
});
