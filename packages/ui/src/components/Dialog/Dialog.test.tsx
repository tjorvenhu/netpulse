import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Button } from '../Button/Button';
import { Input } from '../Input/Input';
import { Dialog } from './Dialog';

function renderDialog(onOpenChange?: (isOpen: boolean) => void) {
  return render(
    <>
      <Dialog
        trigger={<Button>Edit target</Button>}
        title="Edit target"
        description="Changes apply to the next measurement round."
        footer={(close) => (
          <>
            <Button variant="ghost" onPress={close}>
              Cancel
            </Button>
            <Button variant="primary" onPress={close}>
              Save
            </Button>
          </>
        )}
        {...(onOpenChange ? { onOpenChange } : {})}
      >
        <Input label="Name" defaultValue="cloudflare-dns" />
      </Dialog>
      <button type="button">Outside</button>
    </>,
  );
}

describe('Dialog', () => {
  it('moves focus into the dialog, keeps Tab inside and returns focus on Escape', async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    renderDialog(onOpenChange);

    const trigger = screen.getByRole('button', { name: 'Edit target' });
    await user.tab();
    expect(trigger).toHaveFocus();
    await user.keyboard('{Enter}');

    const dialog = await screen.findByRole('dialog', { name: 'Edit target' });
    expect(onOpenChange).toHaveBeenLastCalledWith(true);
    await waitFor(() => expect(dialog).toContainElement(document.activeElement as HTMLElement));
    expect(dialog).toHaveAccessibleDescription('Changes apply to the next measurement round.');

    // Close button, field, two footer buttons: more Tab presses than focusable elements.
    const visited = new Set<Element>();
    for (let step = 0; step < 7; step += 1) {
      await user.tab();
      expect(dialog).toContainElement(document.activeElement as HTMLElement);
      if (document.activeElement) visited.add(document.activeElement);
    }
    expect(visited.size).toBe(4);
    expect(visited).toContain(screen.getByRole('button', { name: 'Close dialog' }));
    expect(visited).toContain(screen.getByRole('textbox', { name: 'Name' }));

    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(onOpenChange).toHaveBeenLastCalledWith(false);
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it('closes through the close button and through the footer', async () => {
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByRole('button', { name: 'Edit target' }));
    await screen.findByRole('dialog');
    await user.click(screen.getByRole('button', { name: 'Close dialog' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    await user.click(screen.getByRole('button', { name: 'Edit target' }));
    await screen.findByRole('dialog');
    await user.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('opens controlled, without a trigger', async () => {
    const onOpenChange = vi.fn();
    const user = userEvent.setup();
    const { rerender } = render(
      <Dialog isOpen={false} onOpenChange={onOpenChange} title="Rotate key">
        The old key stops working at once.
      </Dialog>,
    );
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    rerender(
      <Dialog isOpen onOpenChange={onOpenChange} title="Rotate key">
        The old key stops working at once.
      </Dialog>,
    );
    expect(await screen.findByRole('dialog', { name: 'Rotate key' })).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});
