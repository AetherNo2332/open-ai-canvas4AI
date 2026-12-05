import { afterAll, afterEach, expect, spyOn, test } from "bun:test";
import { Window } from "happy-dom";

const dom = new Window({ url: "http://localhost/" });
for (const key of [
    "window",
    "document",
    "navigator",
    "HTMLElement",
    "HTMLInputElement",
    "HTMLTextAreaElement",
    "HTMLButtonElement",
    "HTMLBodyElement",
    "HTMLHtmlElement",
    "SVGElement",
    "ShadowRoot",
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
    "localStorage",
    "sessionStorage",
    "getComputedStyle",
] as const) {
    const value = key === "window" ? dom : key === "document" ? dom.document : key === "getComputedStyle" ? dom.getComputedStyle.bind(dom) : dom[key];
    Object.defineProperty(globalThis, key, { value, writable: true, configurable: true });
}
Object.defineProperty(globalThis, "__APP_VERSION__", { value: "test", configurable: true });
Object.defineProperty(globalThis, "IS_REACT_ACT_ENVIRONMENT", { value: true, configurable: true });
Object.defineProperty(globalThis, "requestAnimationFrame", { value: dom.requestAnimationFrame.bind(dom), configurable: true });
Object.defineProperty(globalThis, "cancelAnimationFrame", { value: dom.cancelAnimationFrame.bind(dom), configurable: true });
HTMLElement.prototype.scrollIntoView = () => {};
// Happy DOM 的 WAAPI 在取消动画时抛出未处理拒绝；使用 Motion 的浏览器兼容路径。
Object.defineProperty(Element.prototype, "animate", { value: undefined, configurable: true });

const { act } = await import("react");
const { createRoot } = await import("react-dom/client");
const { MemoryRouter } = await import("react-router");
const { QueryClient, QueryClientProvider } = await import("@tanstack/react-query");
const { App, ConfigProvider } = await import("antd");
const { i18n } = await import("../../src/i18n");
const { http, ApiError } = await import("../../src/services/api/request");
const { StudioNavigation } = await import("../../src/components/layout/studio-navigation");
const { WorkspaceTopbarStorage } = await import("../../src/components/layout/workspace-topbar-storage");
const { WorkspaceSidebarCheckin } = await import("../../src/components/layout/workspace-sidebar-checkin");
const { UserAvatar } = await import("../../src/components/layout/user-avatar");
const { SystemAnnouncementCenter } = await import("../../src/components/layout/system-announcement-center");
const { useUserStore } = await import("../../src/stores/use-user-store");
const { usePluginStore } = await import("../../src/stores/use-plugin-store");
const { useAppearanceStore } = await import("../../src/stores/use-appearance-store");
const { accountFileStorageUsageQueryKey } = await import("../../src/lib/account-storage-usage");
const GB = 1024 ** 3;
const user = { id: "7-creator", username: "creator", displayName: "Creator", role: "admin" as const, status: "active" as const };
const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
const host = document.createElement("div");
document.body.append(host);
const root = createRoot(host);
const click = (element: HTMLElement) => act(async () => element.click());
const settle = () =>
    act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 25));
    });
const waitFor = async (predicate: () => boolean) => {
    for (let i = 0; i < 60 && !predicate(); i++) await settle();
    expect(predicate()).toBe(true);
};
const render = async (content: React.ReactNode) =>
    act(async () =>
        root.render(
            <MemoryRouter>
                <QueryClientProvider client={client}>
                    <ConfigProvider theme={{ token: { motion: false } }}>
                        <App>{content}</App>
                    </ConfigProvider>
                </QueryClientProvider>
            </MemoryRouter>,
        ),
    );
const buttons = () => [...document.querySelectorAll<HTMLButtonElement>("button")];
const label = (text: string) => buttons().find((element) => element.getAttribute("aria-label") === text)!;
const openStorage = () => act(async () => label(i18n.t("library.assets.storage.label")).dispatchEvent(new PointerEvent("pointerdown", { button: 0, pointerType: "mouse", bubbles: true, ctrlKey: false })));
const getSpy = spyOn(http, "get");
const postSpy = spyOn(http, "post");

afterEach(async () => {
    await render(null);
    client.clear();
    getSpy.mockReset();
    postSpy.mockReset();
    dom.localStorage.clear();
    dom.sessionStorage.clear();
});
afterAll(async () => {
    await act(async () => root.unmount());
    getSpy.mockRestore();
    postSpy.mockRestore();
    await dom.happyDOM.abort();
});

test("新版导航接入常驻通知、剩余容量、帮助与账户加油站，匿名和插件关闭遵循门禁", async () => {
    useUserStore.setState({ user, hydrated: true });
    const appearance = useAppearanceStore.getState().appearance;
    useAppearanceStore.setState({ appearance: { ...appearance, brandName: "测试工作室" } });
    getSpy.mockImplementation((async (path: string) => {
        if (path === "/resources/storage-usage") return { usage: { usedBytes: 2 * GB, totalBytes: 10 * GB } };
        if (path === "/wallet") return { account: { userId: user.id, availableMicrocredits: 1000000 }, policy: { checkinBonusMicrocredits: 2000000, checkedInToday: false } };
        if (path === "/announcements") return { announcements: [], unreadCount: 2 };
        if (path === "/banner-announcements") return { banners: [{ id: "notice", title: "真实组件通知测试", updatedAt: "2026-12-05", link: "/skills" }] };
        throw new Error(`Unexpected GET ${path}`);
    }) as typeof http.get);
    await render(<StudioNavigation />);
    await waitFor(() => Boolean(host.querySelector(".studio-storage")?.getAttribute("title")?.includes("8.0 GB")));
    expect(host.querySelectorAll(".studio-banner")).toHaveLength(1);
    expect(host.querySelector(".studio-banner")?.textContent).toContain("真实组件通知测试");
    expect(host.querySelector(".studio-storage")?.textContent).toBe("");
    expect(host.querySelector(".studio-storage-menu")).toBeNull();
    await openStorage();
    expect(document.querySelector(".studio-storage-menu")?.textContent).toContain("剩余 8.0 GB");
    expect(document.querySelector(".studio-storage-menu a")?.getAttribute("href")).toBe("/assets");
    expect(document.querySelector('.studio-storage-menu [role="progressbar"]')?.getAttribute("aria-valuenow")).toBe("20");
    await act(async () => document.querySelector('[role="menu"]')?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    await waitFor(() => !document.querySelector(".studio-storage-menu"));
    expect(document.activeElement).toBe(label(i18n.t("library.assets.storage.label")));
    expect(host.querySelector('[data-slot="avatar-fallback"]')?.textContent).toBe("C");
    expect(label(i18n.t("account.layout.announcements.unreadLabel", { count: 2 }))).toBeDefined();

    const openHelp = () => act(async () => label(i18n.t("settings.groups.support")).dispatchEvent(new PointerEvent("pointerdown", { button: 0, pointerType: "mouse", bubbles: true, ctrlKey: false })));
    await openHelp();
    expect(document.querySelector('[role="menu"] a[href="/docs"]')).not.toBeNull();
    await click([...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((element) => element.textContent?.includes(i18n.t("account.feedback.button")))!);
    await waitFor(() => Boolean(document.querySelector(".feedback-modal-root [role=dialog]")));
    expect(document.querySelector('[role="menu"]')).toBeNull();
    expect(document.querySelector(".feedback-header")?.textContent).toContain(i18n.t("account.feedback.heading"));
    await click(document.querySelector<HTMLButtonElement>(".feedback-close")!);
    await waitFor(() => document.querySelector<HTMLElement>(".feedback-modal-root .ant-modal-wrap")?.style.display === "none");
    expect(document.activeElement).toBe(label(i18n.t("settings.groups.support")));

    await click(label(i18n.t("shell.accountMenu")));
    await waitFor(() => Boolean(document.querySelector(".workspace-account-checkin")));
    expect(document.querySelector(".workspace-account-checkin")?.textContent).toContain("测试工作室加油站");
    expect(document.querySelector(".workspace-account-checkin")?.textContent).toContain("+2");
    expect(document.querySelector(".workspace-topbar-account-theme")).toBeNull();
    await click(label(i18n.t("shell.accountMenu")));

    await act(async () => usePluginStore.setState({ pluginStates: { "user-feedback": { effectiveEnabled: false } } } as never));
    await openHelp();
    expect(document.querySelector('[role="menu"]')?.textContent).not.toContain(i18n.t("account.feedback.button"));
    await act(async () => document.querySelector('[role="menu"]')?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    await act(async () => useUserStore.setState({ user: null }));
    expect(host.querySelector(".studio-storage")).toBeNull();
    expect(host.querySelector(".workspace-account-checkin")).toBeNull();
    expect(label(i18n.t("account.layout.announcements.unreadLabel", { count: 2 }))).toBeUndefined();
});

test("容量失败可以重试，不伪造零容量，超额只读使用账户存储状态", async () => {
    let available = false;
    getSpy.mockImplementation((async (path: string) => {
        expect(path).toBe("/resources/storage-usage");
        if (!available) throw new Error("Storage unavailable");
        return { usage: { usedBytes: 12 * GB, totalBytes: 10 * GB, overLimit: true, readOnly: true } };
    }) as typeof http.get);
    await render(<WorkspaceTopbarStorage />);
    await waitFor(() => host.querySelector(".studio-storage")?.getAttribute("title") === i18n.t("account.layout.storage.unavailable"));
    await openStorage();
    expect(document.querySelector(".studio-storage-menu")?.textContent).not.toContain("0 B");
    available = true;
    await click([...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((element) => element.textContent?.includes(i18n.t("account.layout.storage.retryLabel")))!);
    await waitFor(() => Boolean(document.querySelector(".studio-storage-state")));
    expect(host.querySelector(".studio-storage")?.getAttribute("data-tone")).toBe("critical");
    expect(document.querySelector(".studio-storage-menu")?.textContent).toContain("账号只读");
    expect(document.querySelector(".studio-storage-menu")?.textContent).toContain("剩余 0 B");
    expect(document.querySelector('.studio-storage-menu [role="progressbar"]')?.getAttribute("aria-valuenow")).toBe("100");
    expect(client.getQueryData(accountFileStorageUsageQueryKey)).toMatchObject({ readOnly: true });
});

test("加油站复用签到请求，领取后保留已领取状态，积分关闭时不显示入口", async () => {
    useUserStore.setState({ user, features: { ...useUserStore.getState().features, creditsEnabled: true } });
    let checkedInToday = false;
    getSpy.mockImplementation((async (path: string) => {
        expect(path).toBe("/wallet");
        return { account: { userId: user.id, availableMicrocredits: 1000000 }, policy: { checkinBonusMicrocredits: 2000000, checkedInToday } };
    }) as typeof http.get);
    postSpy.mockImplementation((async (path: string) => {
        expect(path).toBe("/wallet/checkin");
        checkedInToday = true;
        throw new ApiError("Already checked in", { status: 409 });
    }) as typeof http.post);
    await render(<WorkspaceSidebarCheckin collapsed={false} variant="menu" />);
    await waitFor(() => Boolean(host.querySelector(".workspace-account-checkin")));
    await click(host.querySelector<HTMLButtonElement>(".workspace-account-checkin")!);
    await waitFor(() => Boolean(host.querySelector(".workspace-account-checkin")?.textContent?.includes("今日已领取")));
    expect(host.querySelector<HTMLButtonElement>(".workspace-account-checkin")?.disabled).toBe(true);
    expect(postSpy).toHaveBeenCalledTimes(1);
    await act(async () => useUserStore.setState({ features: { ...useUserStore.getState().features, creditsEnabled: false } }));
    expect(host.querySelector(".workspace-account-checkin")).toBeNull();
});

test("公告自动提示可关闭，手动打开仍同步已读", async () => {
    const announcement = { id: "system-notice", title: "功能更新", content: "公告正文", publishedAt: "2026-12-05T08:00:00Z", level: "info", pinned: false };
    let unread = 1;
    getSpy.mockImplementation((async (path: string) => {
        expect(path).toBe("/announcements");
        return { announcements: [announcement], unreadCount: unread };
    }) as typeof http.get);
    postSpy.mockImplementation((async (path: string, input: unknown) => {
        expect(path).toBe("/announcements/read");
        expect(input).toEqual({ announcementIds: ["system-notice"] });
        unread = 0;
        return { unreadCount: 0 };
    }) as typeof http.post);
    await render(<SystemAnnouncementCenter userId="announcement-reader" autoOpen />);
    await waitFor(() => Boolean(document.querySelector('[role="dialog"]')?.textContent?.includes("公告正文")));
    await click(buttons().find((element) => element.textContent === i18n.t("account.ui.announcements.dismissToday"))!);
    await waitFor(() => !document.querySelector('[role="dialog"]'));
    expect(dom.localStorage.getItem("yingce.announcements.dismiss-today.announcement-reader")).toContain("system-notice");
    await click(label(i18n.t("account.layout.announcements.unreadLabel", { count: 1 })));
    await waitFor(() => Boolean(label(i18n.t("account.layout.announcements.title"))));
    expect(postSpy).toHaveBeenCalledTimes(1);
    await waitFor(() => Boolean(document.querySelector('[role="dialog"]')?.textContent?.includes("公告正文")));
});

test("Avatar 由 Radix 处理图片加载与失败，回退用户名字首字，切换图片后恢复", async () => {
    const OriginalImage = window.Image;
    class TestImage extends OriginalImage {
        set src(value: string) {
            Object.defineProperty(this, "complete", { value: true, configurable: true });
            Object.defineProperty(this, "naturalWidth", { value: value.includes("broken") ? 0 : 64, configurable: true });
            queueMicrotask(() => this.dispatchEvent(new Event(value.includes("broken") ? "error" : "load")));
        }
    }
    Object.defineProperty(window, "Image", { value: TestImage, configurable: true });
    try {
        await render(<UserAvatar user={{ ...user, avatarUrl: "https://example.test/avatar.png" }} />);
        await waitFor(() => Boolean(host.querySelector('[data-slot="avatar-image"]')));
        expect(host.querySelector("img")?.getAttribute("src")).toBe("https://example.test/avatar.png");
        expect(host.querySelector('[data-slot="avatar-fallback"]')).toBeNull();
        await render(<UserAvatar user={{ ...user, avatarUrl: "https://example.test/broken.png" }} />);
        await waitFor(() => Boolean(host.querySelector('[data-slot="avatar-fallback"]')));
        expect(host.querySelector('[data-slot="avatar-fallback"]')?.textContent).toBe("C");
        await render(<UserAvatar user={{ ...user, avatarUrl: "https://example.test/recovered.png" }} />);
        await waitFor(() => host.querySelector("img")?.getAttribute("src") === "https://example.test/recovered.png");
    } finally {
        Object.defineProperty(window, "Image", { value: OriginalImage, configurable: true });
    }
});
