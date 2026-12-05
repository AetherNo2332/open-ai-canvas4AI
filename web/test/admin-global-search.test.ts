import { expect, test } from "bun:test";
import { runBunHarness } from "./run-bun-harness";

test("后台全局搜索支持键盘跳转，公共分页保留受控页码和空态", async () => {
    const { exitCode, output } = await runBunHarness(["test", "./test/fixtures/admin-global-search.harness.tsx"], 30000);
    expect(exitCode, output).toBe(0);
}, 35000);
