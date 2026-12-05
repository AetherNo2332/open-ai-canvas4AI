import { expect, test } from "bun:test";
import { getStudioNavigationGroups, isStudioNavigationActive } from "../src/components/layout/studio-navigation-items";
import { runBunHarness } from "./run-bun-harness";

test("顶部分类完整收敛业务入口，每条路由只声明一次", () => {
    const groups = getStudioNavigationGroups({ shortDramaEnabled: true, shortplayEnabled: true, pluginCenterEnabled: true, taskCenterEnabled: true, ecommerceEnabled: true, imageWorkbenchEnabled: true, videoWorkbenchEnabled: true }, true);
    expect(groups.map((group) => group.id)).toEqual(["create", "tools", "resources", "history"]);
    const routes = groups.flatMap((group) => group.items.flatMap((item) => ("to" in item ? [item.to] : [])));
    expect(routes.sort()).toEqual(["/canvas", "/projects", "/shortplays", "/ecommerce", "/toolbox/image", "/toolbox/video", "/skills", "/plugins", "/assets", "/tasks"].sort());
    expect(new Set(routes).size).toBe(routes.length);
    expect(groups.flatMap((group) => group.items).filter((item) => "action" in item)).toHaveLength(1);
});

test("功能关闭后隐藏入口和空分类，会话入口遵循回调能力", () => {
    const groups = getStudioNavigationGroups({ shortDramaEnabled: false, shortplayEnabled: false, pluginCenterEnabled: false, taskCenterEnabled: false, ecommerceEnabled: false, imageWorkbenchEnabled: false, videoWorkbenchEnabled: false }, false);
    expect(groups.map((group) => group.id)).toEqual(["create", "resources"]);
    expect(groups[0].items.map((item) => "to" in item && item.to)).toEqual(["/canvas"]);
    expect(groups.flatMap((group) => group.items).some((item) => "action" in item)).toBe(false);
    expect(isStudioNavigationActive("/skills/detail", "/skills")).toBe(true);
    expect(isStudioNavigationActive("/skills-extra", "/skills")).toBe(false);
});

test("短剧两条产品线、插件和记录开关互相独立，会话历史不依赖任务中心", () => {
    const features = { shortDramaEnabled: false, shortplayEnabled: true, pluginCenterEnabled: false, taskCenterEnabled: false, ecommerceEnabled: true, imageWorkbenchEnabled: false, videoWorkbenchEnabled: true };
    const groups = getStudioNavigationGroups(features, true);
    const paths = groups.flatMap((group) => group.items.flatMap((item) => ("to" in item ? [item.to] : [])));
    expect(paths).toContain("/shortplays");
    expect(paths).not.toContain("/projects");
    expect(paths).not.toContain("/plugins");
    expect(paths).not.toContain("/tasks");
    expect(paths).toContain("/ecommerce");
    expect(paths).toContain("/toolbox/video");
    expect(paths).not.toContain("/toolbox/image");
    expect(groups.find((group) => group.id === "history")?.items).toHaveLength(1);
    const inverse = getStudioNavigationGroups({ ...features, shortDramaEnabled: true, shortplayEnabled: false }, false);
    expect(inverse[0].items.flatMap((item) => ("to" in item ? [item.to] : []))).toEqual(["/canvas", "/projects"]);
});

test("真实分类菜单支持跳转、折叠和会话回调", async () => {
    const { exitCode, output } = await runBunHarness(["test", "./test/fixtures/studio-navigation-menu.harness.tsx"], 30000);
    expect(exitCode, output).toBe(0);
}, 35000);
