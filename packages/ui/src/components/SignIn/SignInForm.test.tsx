import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { SignInForm } from './SignInForm';

describe('SignInForm', () => {
  it('offers a passkey only when the app handles it', () => {
    const { rerender } = render(
      <SignInForm step="credentials" onCredentials={vi.fn()} onCode={vi.fn()} />,
    );
    expect(screen.queryByRole('button', { name: 'Sign in with a passkey' })).toBeNull();
    rerender(
      <SignInForm
        step="credentials"
        onCredentials={vi.fn()}
        onCode={vi.fn()}
        onPasskey={vi.fn()}
      />,
    );
    expect(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeTruthy();
  });

  it('uses a passkey instead of the code', async () => {
    const user = userEvent.setup();
    const onPasskey = vi.fn();
    render(
      <SignInForm
        step="mfa"
        onCredentials={vi.fn()}
        onCode={vi.fn()}
        onPasskey={onPasskey}
        codeAvailable={false}
      />,
    );
    expect(screen.queryByLabelText(/Code from your authenticator app/)).toBeNull();
    expect(screen.getByText('This account confirms the sign-in with a passkey.')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Use a passkey' }));
    expect(onPasskey).toHaveBeenCalledOnce();
  });
});
