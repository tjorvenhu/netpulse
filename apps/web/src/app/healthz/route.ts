export const dynamic = 'force-dynamic';

/** Liveness of the app server. Says nothing about the API: that is /status. */
export function GET() {
  return Response.json({ status: 'ok' }, { headers: { 'Cache-Control': 'no-store' } });
}
