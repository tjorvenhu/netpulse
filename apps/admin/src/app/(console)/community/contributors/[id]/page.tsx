import { redirect } from 'next/navigation';

interface LegacyContributorPageProps {
  params: Promise<{ id: string }>;
}

/** The global search links contributors under /community/contributors. The page lives under /contributors. */
export default async function LegacyContributorPage({ params }: LegacyContributorPageProps) {
  const { id } = await params;
  redirect(`/contributors/${encodeURIComponent(decodeURIComponent(id))}`);
}
