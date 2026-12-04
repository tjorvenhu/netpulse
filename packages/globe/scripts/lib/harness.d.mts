import type { Browser, Page } from "@playwright/test";

export declare const packageDir: string;
export declare function startHarness(): Promise<{ url: string; close: () => Promise<void> }>;
export declare function chromiumArgs(renderer?: "swiftshader" | "gpu" | "none"): string[];
export declare function launch(renderer?: "swiftshader" | "gpu" | "none"): Promise<Browser>;
export declare function waitForGlobe(page: Page, options?: { settle?: number }): Promise<void>;
