import { buildSecurityTxt } from '../../../lib/securityTxt';

export const dynamic = 'force-dynamic';

/** RFC 9116. 404 without NETPULSE_SECURITY_CONTACT: the project has no contact to invent. */
export function GET() {
  const body = buildSecurityTxt({
    contact: process.env.NETPULSE_SECURITY_CONTACT,
    policyUrl: process.env.NETPULSE_SECURITY_POLICY_URL,
    publicUrl: process.env.NETPULSE_PUBLIC_URL,
    now: new Date(),
  });
  if (body === null) {
    return new Response('Not Found\n', {
      status: 404,
      headers: { 'Content-Type': 'text/plain; charset=utf-8', 'Cache-Control': 'no-store' },
    });
  }
  return new Response(body, {
    headers: {
      'Content-Type': 'text/plain; charset=utf-8',
      'Cache-Control': 'public, max-age=3600',
    },
  });
}
