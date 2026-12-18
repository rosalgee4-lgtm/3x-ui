import { describe, expect, it, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';

import BulkAttachInboundsModal from '@/pages/clients/BulkAttachInboundsModal';
import type { InboundOption } from '@/hooks/useClients';

import { renderWithProviders } from './test-utils';

describe('BulkAttachInboundsModal', () => {
  it('names why an attach failed, such as two clients sharing one Snell password', async () => {
    const reason = 'snell-in: two clients of this inbound share one password';
    const onSubmit = vi.fn().mockResolvedValue({ attached: [], skipped: [], errors: [reason] });
    const inbound = { id: 3, protocol: 'snell', tag: 'snell-in', remark: 'snell' } as InboundOption;
    renderWithProviders(
      <BulkAttachInboundsModal
        open
        count={2}
        inbounds={[inbound]}
        onOpenChange={() => {}}
        onSubmit={onSubmit}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Select all' }));
    fireEvent.click(screen.getByRole('button', { name: 'Attach Clients To…' }));

    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith([3]));
    const toast = `Attached 0, skipped 0, errors 1. — ${reason}`;
    expect((await screen.findByText(toast)).textContent).toBe(toast);
  });
});
