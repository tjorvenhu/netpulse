import type * as AdminDirect from './types-admin';
import type * as PublicDirect from './types-public';
import type { AdminWire, LatencyMatrix, PublicWire, SavedView } from './index';

describe('generated contract types', () => {
  it('are exported as namespaces next to the hand-written types of the same name', () => {
    expectTypeOf<AdminWire.SavedView>().toEqualTypeOf<AdminDirect.SavedView>();
    expectTypeOf<PublicWire.LatencyMatrix>().toEqualTypeOf<PublicDirect.LatencyMatrix>();
    // The flat names stay the hand-written ones.
    expectTypeOf<SavedView>().not.toEqualTypeOf<AdminWire.SavedView>();
    expectTypeOf<LatencyMatrix>().not.toEqualTypeOf<PublicWire.LatencyMatrix>();
  });
});
