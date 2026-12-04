import { ApiError } from '../errors';
import { foldName, nameProblem } from './names';
import { demoClient } from './testkit';

const ZERO_WIDTH_SPACE = String.fromCodePoint(0x200b);
const COMBINING_DIAERESIS = String.fromCodePoint(0x0308);

describe('foldName', () => {
  it.each([
    ['Admin', 'admin'],
    ['аdmin', 'admin'], // Cyrillic a
    ['ＡＤＭＩＮ', 'admin'],
    ['Ädmin', 'admin'],
    [`A${COMBINING_DIAERESIS}dmin`, 'admin'],
    [`ad${ZERO_WIDTH_SPACE}min`, 'admin'],
    ['adm1n', 'admin'],
    ['n3tpulse', 'netpuise'],
    ['$upp0rt', 'support'],
    ['@dmin', 'admin'],
    ['Straße', 'strasse'],
    ['Łódź', 'iodz'],
    ['Μοd', 'mod'], // Greek capital Mu and omicron
    ['Team #2', 'team 2'],
  ])('%s folds to %s', (input, want) => {
    expect(foldName(input)).toBe(want);
  });
});

describe('nameProblem', () => {
  const reserved = ['admin', 'netpulse', 'api', 'me', 'new', 'settings', 'partner-lab', 'null'];

  it.each([
    ['NetPulse Fan', 'brand'],
    ['n3tpulse', 'brand'],
    ['аdmin', 'impersonation'],
    ['ＳＵＰＰＯＲＴ', 'impersonation'],
    ['Ädmin', 'impersonation'],
    ['adm1n', 'impersonation'],
    ['0fficial', 'impersonation'],
    ['s u p p o r t', 'impersonation'],
    ['Sys Op', 'impersonation'],
    ['M0D', 'impersonation'],
    ['Sh1t Happens', 'not_allowed'],
    ['API', 'reserved'],
    ['Partner Lab Berlin', 'reserved'],
  ])('refuses %s (%s)', (name, code) => {
    expect(nameProblem(name, 'display name', reserved)?.code).toBe(code);
  });

  it.each([
    'Modesty',
    'Nocturne',
    'Teamster',
    'Me and my nodes',
    'New York Lab',
    'Jürgen Müller',
    'Олег',
    '',
  ])('accepts %s', (name) => {
    expect(nameProblem(name, 'display name', reserved)).toBeNull();
  });

  it('words the message like the server', () => {
    expect(nameProblem('admin', 'display name')).toEqual({
      code: 'impersonation',
      fieldCode: 'reserved_name',
      message: 'The display name must not suggest an official role.',
    });
    expect(nameProblem('kkk', 'handle')?.fieldCode).toBe('name_not_allowed');
  });
});

describe('demo profile save', () => {
  it('refuses a reserved display name with the code of the API', async () => {
    const client = demoClient(57);
    const { profile } = (await client.public.contributor.dashboard()).data;
    expect(profile).not.toBeNull();
    const body = {
      handle: profile?.handle ?? 'night-owl',
      display_name: 'аdmin',
      bio: '',
      website: '',
      is_public: false,
      on_leaderboard: false,
      show_countries: false,
      show_networks: false,
      show_since: true,
    };
    const error = await client.public.contributor.saveProfile(body).then(
      () => null,
      (caught: unknown) => caught,
    );
    expect(error).toBeInstanceOf(ApiError);
    const problem = error as ApiError;
    expect(problem.code).toBe('validation');
    expect(problem.fieldCodes).toEqual({ display_name: 'reserved_name' });
    expect(problem.fieldErrors.display_name).toBe(
      'The display name must not suggest an official role.',
    );

    const saved = await client.public.contributor.saveProfile({ ...body, display_name: 'Modesty' });
    expect(saved.data.display_name).toBe('Modesty');
  });
});
