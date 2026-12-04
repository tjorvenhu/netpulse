import { render, screen, within } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { RecoveryCodeList } from './RecoveryCodeList';
import { groupKey, TotpSecret } from './TotpSecret';

const SECRET = 'JBSWY3DPEHPK3PXP';
const URI = `otpauth://totp/Demo:a%40example.org?secret=${SECRET}&issuer=Demo`;

describe('TotpSecret', () => {
  it('groups the key in fours', () => {
    expect(groupKey(SECRET)).toEqual(['JBSW', 'Y3DP', 'EHPK', '3PXP']);
    expect(groupKey('ABCDEF')).toEqual(['ABCD', 'EF']);
  });

  it('shows the key, the setup link as text and a link that opens the app', () => {
    render(<TotpSecret secret={SECRET} uri={URI} />);
    const key = screen.getByRole('group', { name: 'Key' });
    expect(key.textContent).toContain('JBSWY3DPEHPK3PXP'.slice(0, 4));
    expect(within(key).getByRole('button', { name: 'Copy key' })).toBeTruthy();
    expect(screen.getByText(URI)).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Open in authenticator app' }).getAttribute('href')).toBe(URI);
  });
});

describe('RecoveryCodeList', () => {
  it('lists every code with download, copy and the actions of the app', () => {
    const codes = ['aaaaa-bbbbb', 'ccccc-ddddd'];
    render(
      <RecoveryCodeList
        codes={codes}
        fileHeading="Recovery codes"
        actions={<button type="button">Done</button>}
      />,
    );
    const list = screen.getByRole('list', { name: 'Recovery codes' });
    expect(within(list).getAllByRole('listitem').map((item) => item.textContent)).toEqual(codes);
    expect(screen.getByRole('button', { name: 'Download as text file' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Copy recovery codes' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Done' })).toBeTruthy();
  });
});
