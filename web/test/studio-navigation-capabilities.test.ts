import { expect, test } from "bun:test";
import { runBunHarness } from "./run-bun-harness";

test("新版顶栏消费真实入口并保留存储、公告、签到和反馈的状态边界", async () => {
    const { exitCode, output } = await runBunHarness(["test", "./test/fixtures/studio-navigation-capabilities.harness.tsx"], 45000);
    expect(exitCode, output).toBe(0);
}, 50000);
