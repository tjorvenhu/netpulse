import { describe, expect, it } from 'vitest';

import { cityLabel, locationAction, type LocationValue } from './location';

const messages = { countryRequired: 'country', cityRequired: 'city', invalidNumber: 'number' };

const base: LocationValue = {
  country: 'DE',
  cityId: null,
  manual: false,
  city: 'Frankfurt',
  latitude: '50.11',
  longitude: '8.68',
};

describe('location form', () => {
  it('sends only the id of a place from the list', () => {
    expect(locationAction({ ...base, cityId: '2867714' }, messages)).toEqual({
      ok: true,
      action: { action: 'set_location', city_id: 2867714 },
    });
  });

  it('asks for country and place', () => {
    expect(locationAction({ ...base, country: null }, messages)).toEqual({
      ok: false,
      errors: { country: 'country', city_id: 'city' },
    });
  });

  it('sends coordinates typed by hand', () => {
    expect(locationAction({ ...base, manual: true, city: ' Kiel ', latitude: '54.32', longitude: '10.13' }, messages)).toEqual({
      ok: true,
      action: { action: 'set_location', country: 'DE', city: 'Kiel', latitude: 54.32, longitude: 10.13 },
    });
    expect(locationAction({ ...base, manual: true, latitude: '', longitude: 'x' }, messages)).toEqual({
      ok: false,
      errors: { latitude: 'number', longitude: 'number' },
    });
  });

  it('labels a place with its region', () => {
    const munich = { id: 1, name: 'Munich', admin1: 'Bavaria', country: 'DE', latitude: 0, longitude: 0, population: 1 };
    expect(cityLabel(munich)).toBe('Munich, Bavaria');
    expect(cityLabel({ ...munich, name: 'Hamburg', admin1: 'Hamburg' })).toBe('Hamburg');
    expect(cityLabel({ ...munich, admin1: '' })).toBe('Munich');
  });
});
