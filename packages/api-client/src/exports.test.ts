import type * as AdminDirect from './types-admin';
import type * as PublicDirect from './types-public';
import type { AdminWire, LatencyMatrix, PublicWire, SavedView } from './index';

describe('generated contract types', () => {
  it('are exported as namespaces next to the hand-written types of the same name', () => {
    expectTypeOf<AdminWire.SavedView>().toEqualTypeOf<AdminDirect.SavedView>();
    expectTypeOf<PublicWire.LatencyMatrix>().toEqualTypeOf<PublicDirect.LatencyMatrix>();
    // SavedView and LatencyMatrix follow the server: the flat names are the generated shapes.
    expectTypeOf<SavedView>().toEqualTypeOf<AdminWire.SavedView>();
    expectTypeOf<LatencyMatrix>().toEqualTypeOf<PublicWire.LatencyMatrix>();
  });
});
