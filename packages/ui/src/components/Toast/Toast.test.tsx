import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { toast, ToastProvider, useToast } from './Toast';

const shown: string[] = [];

afterEach(() => {
  act(() => {
    for (const id of shown.splice(0)) toast.dismiss(id);
  });
});

describe('Toast', () => {
  it('renders the text of a toast in a polite live region', async () => {
    render(<ToastProvider />);
    expect(screen.queryByRole('region')).not.toBeInTheDocument();

    act(() => {
      shown.push(toast.ok('Target saved', 'The next round uses it.'));
    });

    const title = await screen.findByText('Target saved');
    const live = title.closest('[role="status"]');
    expect(live).not.toBeNull();
    expect(live).toHaveAttribute('aria-live', 'polite');
    expect(live).toHaveTextContent('The next round uses it.');
    expect(screen.getByRole('region', { name: 'Notifications' })).toBeInTheDocument();
  });

  it('announces errors assertively', async () => {
    render(<ToastProvider />);
    act(() => {
      shown.push(toast.error('Could not save the target'));
    });
    const title = await screen.findByText('Could not save the target');
    expect(title.closest('[role="alert"]')).not.toBeNull();
    expect(title.closest('[data-tone]')).toHaveAttribute('data-tone', 'crit');
  });

  it('is dismissed by its button and runs its action', async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    render(<ToastProvider />);

    act(() => {
      shown.push(toast.show({ title: 'Node removed', action: { label: 'Undo', onAction } }));
    });
    await screen.findByText('Node removed');
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(onAction).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByText('Node removed')).not.toBeInTheDocument());

    act(() => {
      shown.push(toast.show({ title: 'Export ready', tone: 'info' }));
    });
    await screen.findByText('Export ready');
    await user.click(screen.getByRole('button', { name: 'Dismiss' }));
    await waitFor(() => expect(screen.queryByText('Export ready')).not.toBeInTheDocument());
  });

  it('leaves after its timeout, errors stay', async () => {
    vi.useFakeTimers();
    try {
      render(<ToastProvider />);
      act(() => {
        shown.push(toast.show({ title: 'Copied', timeout: 1000 }));
        shown.push(toast.error('Request failed'));
      });
      expect(screen.getByText('Copied')).toBeInTheDocument();
      act(() => {
        vi.advanceTimersByTime(1500);
      });
      expect(screen.queryByText('Copied')).not.toBeInTheDocument();
      act(() => {
        vi.advanceTimersByTime(60_000);
      });
      expect(screen.getByText('Request failed')).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it('returns the same api from the hook', () => {
    let api: ReturnType<typeof useToast> | undefined;
    function Probe() {
      api = useToast();
      return null;
    }
    render(<Probe />);
    expect(api).toBe(toast);
  });
});
