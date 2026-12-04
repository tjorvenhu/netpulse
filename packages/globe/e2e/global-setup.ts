import { startHarness } from "../scripts/lib/harness.mjs";

export default async function globalSetup(): Promise<() => Promise<void>> {
  const harness = await startHarness();
  // Worker processes inherit the environment of this process.
  process.env["GLOBE_HARNESS_URL"] = harness.url;
  return async () => {
    await harness.close();
  };
}
