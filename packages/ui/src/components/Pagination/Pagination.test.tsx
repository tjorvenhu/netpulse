import { I18nProvider } from '@netpulse/i18n/react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Pagination } from './Pagination';

describe('Pagination', () => {
  it('shows the range and moves to the next page', async () => {
    const user = userEvent.setup();
    const onPageChange = vi.fn();
    render(<Pagination page={1} pageSize={50} total={1240} onPageChange={onPageChange} />);

    expect(screen.getByRole('navigation', { name: 'Pagination' })).toBeInTheDocument();
    expect(screen.getByText('1 to 50 of 1,240')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled();

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    expect(onPageChange).toHaveBeenCalledWith(2);
  });

  it('ends the range at the total and stops on the last page', async () => {
    const user = userEvent.setup();
    const onPageChange = vi.fn();
    render(<Pagination page={25} pageSize={50} total={1240} onPageChange={onPageChange} />);

    expect(screen.getByText('1,201 to 1,240 of 1,240')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled();

    await user.click(screen.getByRole('button', { name: 'Previous page' }));
    expect(onPageChange).toHaveBeenCalledWith(24);
  });

  it('names an empty list instead of counting from 1 to 0', () => {
    render(<Pagination page={1} pageSize={50} total={0} onPageChange={() => {}} />);
    expect(screen.getByText('No rows')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled();
  });

  it('works without a total through hasNext', async () => {
    const user = userEvent.setup();
    const onPageChange = vi.fn();
    const { rerender } = render(
      <Pagination page={3} pageSize={50} total={null} hasNext onPageChange={onPageChange} aria-label="Audit log pages" />,
    );
    expect(screen.getByRole('navigation', { name: 'Audit log pages' })).toBeInTheDocument();
    expect(screen.getByText('Page 3')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    expect(onPageChange).toHaveBeenCalledWith(4);

    rerender(<Pagination page={4} pageSize={50} total={null} hasNext={false} onPageChange={onPageChange} />);
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled();
  });

  it('changes the page size', async () => {
    const user = userEvent.setup();
    const onPageSizeChange = vi.fn();
    render(
      <Pagination
        page={1}
        pageSize={50}
        total={1240}
        onPageChange={() => {}}
        pageSizeOptions={[25, 50, 100]}
        onPageSizeChange={onPageSizeChange}
      />,
    );

    await user.click(screen.getByRole('button', { name: /Rows per page/ }));
    await user.click(await screen.findByRole('option', { name: '100' }));
    expect(onPageSizeChange).toHaveBeenCalledWith(100);
  });

  it('shows no page size select without options', () => {
    render(<Pagination page={1} pageSize={50} total={10} onPageChange={() => {}} />);
    expect(screen.queryByText('Rows per page')).not.toBeInTheDocument();
  });

  it('speaks German', () => {
    render(
      <I18nProvider locale="de">
        <Pagination page={2} pageSize={50} total={1240} onPageChange={() => {}} />
      </I18nProvider>,
    );
    expect(screen.getByRole('navigation', { name: 'Seitennavigation' })).toBeInTheDocument();
    expect(screen.getByText('51 bis 100 von 1.240')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Nächste Seite' })).toBeEnabled();
  });
});
