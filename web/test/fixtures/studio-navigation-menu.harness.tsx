import { afterAll, expect, test } from "bun:test";
import { Window } from "happy-dom";

const dom = new Window({ url: "http://localhost/" });
for (const key of [
    "window",
    "document",
    "navigator",
    "HTMLElement",
    "HTMLInputElement",
    "HTMLButtonElement",
    "Element",
    "Node",
    "NodeFilter",
    "Event",
    "MouseEvent",
    "PointerEvent",
    "KeyboardEvent",
    "CustomEvent",
    "MutationObserver",
    "ResizeObserver",
    "getComputedStyle",
] as const) {
    const value = key === "window" ? dom : key === "document" ? dom.document : key === "getComputedStyle" ? dom.getComputedStyle.bind(dom) : dom[key];
    Object.defineProperty(globalThis, key, { value, writable: true, configurable: true });
}
Object.defineProperty(globalThis, "IS_REACT_ACT_ENVIRONMENT", { value: true, configurable: true });
Object.defineProperty(globalThis, "requestAnimationFrame", { value: dom.requestAnimationFrame.bind(dom), configurable: true });
Object.defineProperty(globalThis, "cancelAnimationFrame", { value: dom.cancelAnimationFrame.bind(dom), configurable: true });
HTMLElement.prototype.scrollIntoView = () => {};
const { act } = await import("react");
const { createRoot } = await import("react-dom/client");
const { MemoryRouter, useLocation } = await import("react-router");
const { StudioNavigationMenu } = await import("../../src/components/layout/studio-navigation-menu");
const { getStudioNavigationGroups } = await import("../../src/components/layout/studio-navigation-items");
const { i18n } = await import("../../src/i18n");
afterAll(() => dom.happyDOM.abort());

test("分类折叠不会关闭菜单，链接跳转和会话命令各执行一次", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    let historyOpened = 0;
    const groups = getStudioNavigationGroups({ shortDramaEnabled: true, shortplayEnabled: true, pluginCenterEnabled: true, taskCenterEnabled: true, ecommerceEnabled: true, imageWorkbenchEnabled: true, videoWorkbenchEnabled: true }, true);
    const translate = (key: string) => i18n.t(key, { lng: "zh-CN" });
    function Page() {
        const { pathname } = useLocation();
        return (
            <>
                <StudioNavigationMenu groups={groups} pathname={pathname} label="主导航" openLabel="打开导航" translate={translate} historyLabel="会话历史 (1)" onOpenHistory={() => historyOpened++} />
                <output>{pathname}</output>
            </>
        );
    }
    const click = async (element: HTMLElement) =>
        act(async () => {
            element.click();
        });
    const open = async (element: HTMLElement) =>
        act(async () => {
            element.dispatchEvent(new PointerEvent("pointerdown", { button: 0, pointerType: "mouse", bubbles: true, ctrlKey: false }));
        });
    try {
        await act(async () =>
            root.render(
                <MemoryRouter>
                    <Page />
                </MemoryRouter>,
            ),
        );
        await open(host.querySelector<HTMLButtonElement>(".studio-navigation-desktop button")!);
        expect(document.querySelectorAll('[role="menu"] a[href="/canvas"]')).toHaveLength(1);
        await click(document.querySelector<HTMLAnchorElement>('[role="menu"] a[href="/canvas"]')!);
        expect(host.querySelector("output")?.textContent).toBe("/canvas");
        await open(host.querySelector<HTMLButtonElement>('[aria-label="打开导航"]')!);
        const resourceToggle = [...document.querySelectorAll<HTMLElement>(".studio-navigation-group-toggle")].find((item) => item.textContent === "资源")!;
        expect(resourceToggle.getAttribute("aria-expanded")).toBe("false");
        await click(resourceToggle);
        expect(resourceToggle.getAttribute("aria-expanded")).toBe("true");
        expect(document.querySelector('[role="menu"] a[href="/skills"]')).not.toBeNull();
        await click(resourceToggle);
        expect(resourceToggle.getAttribute("aria-expanded")).toBe("false");
        expect(document.querySelector('[role="menu"] a[href="/skills"]')).toBeNull();
        const historyToggle = [...document.querySelectorAll<HTMLElement>(".studio-navigation-group-toggle")].find((item) => item.textContent === "历史")!;
        await click(historyToggle);
        await click([...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) => item.textContent === "会话历史 (1)")!);
        expect(historyOpened).toBe(1);
        expect(document.querySelector('[role="menu"]')).toBeNull();
    } finally {
        await act(async () => root.unmount());
        host.remove();
    }
});
