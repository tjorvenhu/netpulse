import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { Button } from '../Button/Button';
import { ConfirmDialog } from './ConfirmDialog';
import { ConfirmProvider, useConfirm } from './ConfirmProvider';

function Harness({ onConfirm }: { onConfirm: () => void | Promise<void> }) {
  const [isOpen, setOpen] = useState(true);
  return (
    <ConfirmDialog
      isOpen={isOpen}
      onOpenChange={setOpen}
      title="Revoke node fra-03?"
      description="The node stops measuring at once. This cannot be undone."
      confirmLabel="Revoke"
      tone="danger"
      onConfirm={onConfirm}
    />
  );
}

describe('ConfirmDialog', () => {
  it('calls onConfirm on confirm and closes', async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    render(<Harness onConfirm={onConfirm} />);

    const dialog = await screen.findByRole('alertdialog', { name: 'Revoke node fra-03?' });
    expect(dialog).toHaveTextContent('This cannot be undone.');
    await user.click(screen.getByRole('button', { name: 'Revoke' }));

    expect(onConfirm).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument());
  });

  it('does not call onConfirm on cancel or Escape', async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    const { unmount } = render(<Harness onConfirm={onConfirm} />);

    await screen.findByRole('alertdialog');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument());
    unmount();

    render(<Harness onConfirm={onConfirm} />);
    await screen.findByRole('alertdialog');
    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument());
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it('puts the focus on Cancel for a dangerous action', async () => {
    render(<Harness onConfirm={() => {}} />);
    await screen.findByRole('alertdialog');
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toHaveFocus());
  });

  it('shows loading while the promise runs and stays open when it rejects', async () => {
    const user = userEvent.setup();
    let reject: (reason: Error) => void = () => {};
    const onConfirm = vi.fn(
      () =>
        new Promise<void>((_resolve, rejectPromise) => {
          reject = rejectPromise;
        }),
    );
    render(<Harness onConfirm={onConfirm} />);

    await screen.findByRole('alertdialog');
    const confirm = screen.getByRole('button', { name: 'Revoke' });
    await user.click(confirm);
    await waitFor(() => expect(confirm).toHaveAttribute('data-loading', 'true'));
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled();

    reject(new Error('503'));
    await waitFor(() => expect(confirm).not.toHaveAttribute('data-loading'));
    expect(screen.getByRole('alertdialog')).toBeInTheDocument();
  });
});

function Asker({ onAnswer }: { onAnswer: (confirmed: boolean) => void }) {
  const confirm = useConfirm();
  return (
    <Button
      onPress={async () => {
        onAnswer(
          await confirm({ title: 'Delete this key?', confirmLabel: 'Delete', tone: 'danger' }),
        );
      }}
    >
      Delete key
    </Button>
  );
}

describe('useConfirm', () => {
  it('resolves to true on confirm and to false on cancel', async () => {
    const user = userEvent.setup();
    const onAnswer = vi.fn();
    render(
      <ConfirmProvider>
        <Asker onAnswer={onAnswer} />
      </ConfirmProvider>,
    );

    await user.click(screen.getByRole('button', { name: 'Delete key' }));
    await screen.findByRole('alertdialog', { name: 'Delete this key?' });
    await user.click(screen.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(onAnswer).toHaveBeenLastCalledWith(true));
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument());

    await user.click(screen.getByRole('button', { name: 'Delete key' }));
    await screen.findByRole('alertdialog');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(onAnswer).toHaveBeenLastCalledWith(false));
    expect(onAnswer).toHaveBeenCalledTimes(2);
  });

  it('throws without a provider', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => render(<Asker onAnswer={() => {}} />)).toThrow(/ConfirmProvider/);
    spy.mockRestore();
  });
});
