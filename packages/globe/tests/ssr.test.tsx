// @vitest-environment node
import { renderToString } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { GlobeView } from "../src/index";
import { sampleData } from "./helpers";

// The host app renders GlobeView inside a server-rendered page. On the server
// it must neither touch browser globals nor pull in a renderer.
describe("server rendering", () => {
  it("renders the placeholder without window, document or WebGL", () => {
    expect(typeof window).toBe("undefined");
    const html = renderToString(<GlobeView data={sampleData()} className="host" style={{ height: 400 }} />);
    expect(html).toContain('data-globe-mode="pending"');
    expect(html).toContain("host");
    expect(html).not.toContain("<canvas");
  });
});
