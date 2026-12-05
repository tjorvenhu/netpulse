import { settle } from '@netpulse/api-client';
import { EmptyState, ErrorState, Link, PageHeader, Section } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('sources.title');

/**
 * Sources of the globe imagery and borders, as listed in packages/globe/NOTICE.md. Names and
 * credits are proper nouns and stay untranslated.
 */
const IMAGERY = [
  {
    id: 'bmng',
    name: 'Blue Marble: Next Generation (July 2004)',
    credit: 'NASA Earth Observatory, Reto Stöckli',
    use: 'day',
    license: 'nasa',
    url: 'https://earthobservatory.nasa.gov/features/BlueMarble',
  },
  {
    id: 'gebco',
    name: 'Blue Marble: Next Generation topography (GEBCO_08)',
    credit: 'NASA Earth Observatory; GEBCO',
    use: 'relief',
    license: 'nasa',
    url: 'https://earthobservatory.nasa.gov/features/BlueMarble',
  },
  {
    id: 'black-marble',
    name: 'Earth at Night (Black Marble) 2016',
    credit:
      'NASA Earth Observatory, Joshua Stevens; Suomi NPP VIIRS data, Miguel Román, NASA Goddard Space Flight Center',
    use: 'night',
    license: 'nasa',
    url: 'https://earthobservatory.nasa.gov/features/NightLights',
  },
  {
    id: 'natural-earth',
    name: 'Natural Earth, admin 0 countries (1:110m, 1:50m)',
    credit: 'Natural Earth',
    use: 'borders',
    license: 'public',
    url: 'https://www.naturalearthdata.com/about/terms-of-use/',
  },
  {
    id: 'world-atlas',
    name: 'world-atlas 2.0.2',
    credit: 'Mike Bostock',
    use: 'topojson',
    license: 'isc',
    url: 'https://github.com/topojson/world-atlas',
  },
] as const;

/** Tables compiled into the server, as listed in backend/internal/geo/NOTICE.md. */
const REFERENCE = [
  {
    id: 'geonames-countries',
    name: 'GeoNames, country info',
    use: 'countries',
    url: 'https://www.geonames.org',
  },
  {
    id: 'geonames-cities',
    name: 'GeoNames, cities5000 with admin1 names and German and English alternate names',
    use: 'places',
    url: 'https://www.geonames.org',
  },
  {
    id: 'worldbank',
    name: 'World Bank Open Data, SP.POP.TOTL and IT.NET.USER.ZS',
    use: 'population',
    url: 'https://data.worldbank.org',
  },
] as const;

/** External data with license and origin: SiteMeta.attributions as a table. */
export default async function DataSourcesPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.meta());

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('sources.title')}
        description={t('sources.description')}
        demo={result.envelope?.meta.demo}
      />
      <p className="site-prose">{t('sources.own')}</p>
      {!result.ok ? (
        <ErrorState problem={result.problem} />
      ) : result.envelope.data.attributions.length === 0 ? (
        <EmptyState title={t('sources.emptyTitle')} description={t('sources.emptyText')} />
      ) : (
        <div className="site-table-scroll">
          <table className="site-table">
            <thead>
              <tr>
                <th scope="col">{t('sources.name')}</th>
                <th scope="col">{t('sources.license')}</th>
                <th scope="col">{t('sources.link')}</th>
              </tr>
            </thead>
            <tbody>
              {result.envelope.data.attributions.map((source) => (
                <tr key={source.id}>
                  <td>{source.name}</td>
                  <td className="np-mono">{source.license}</td>
                  <td>
                    <Link href={source.url}>{source.url}</Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <Section title={t('sources.imagery.title')} description={t('sources.imagery.note')}>
        <div id="imagery" className="site-table-scroll">
          <table className="site-table">
            <thead>
              <tr>
                <th scope="col">{t('sources.name')}</th>
                <th scope="col">{t('sources.imagery.use')}</th>
                <th scope="col">{t('sources.imagery.credit')}</th>
                <th scope="col">{t('sources.license')}</th>
              </tr>
            </thead>
            <tbody>
              {IMAGERY.map((source) => (
                <tr key={source.id}>
                  <td>
                    <Link href={source.url}>{source.name}</Link>
                  </td>
                  <td>{t(`sources.imagery.uses.${source.use}`)}</td>
                  <td>{source.credit}</td>
                  <td>{t(`sources.imagery.licenses.${source.license}`)}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <p className="site-prose">{t('sources.imagery.endorsement')}</p>
        </div>
      </Section>

      <Section title={t('sources.reference.title')} description={t('sources.reference.note')}>
        <div id="reference" className="site-table-scroll">
          <table className="site-table">
            <thead>
              <tr>
                <th scope="col">{t('sources.name')}</th>
                <th scope="col">{t('sources.imagery.use')}</th>
                <th scope="col">{t('sources.license')}</th>
              </tr>
            </thead>
            <tbody>
              {REFERENCE.map((source) => (
                <tr key={source.id}>
                  <td>
                    <Link href={source.url}>{source.name}</Link>
                  </td>
                  <td>{t(`sources.reference.uses.${source.use}`)}</td>
                  <td>{t('sources.reference.licenses.ccby')}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Section>
    </div>
  );
}
