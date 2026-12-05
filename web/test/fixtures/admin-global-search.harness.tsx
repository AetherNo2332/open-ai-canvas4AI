import { afterAll, expect, test } from "bun:test";
import { Window } from "happy-dom";

const dom = new Window({ url: "http://localhost/admin" });
for (const [key, value] of Object.entries({
    window: dom,
    document: dom.document,
    navigator: dom.navigator,
    HTMLElement: dom.HTMLElement,
    HTMLAnchorElement: dom.HTMLAnchorElement,
    HTMLTextAreaElement: dom.HTMLTextAreaElement,
    HTMLInputElement: dom.HTMLInputElement,
    HTMLBodyElement: dom.HTMLBodyElement,
    HTMLHtmlElement: dom.HTMLHtmlElement,
    Element: dom.Element,
    Node: dom.Node,
    SVGElement: dom.SVGElement,
    ShadowRoot: dom.ShadowRoot,
    Event: dom.Event,
    MouseEvent: dom.MouseEvent,
    KeyboardEvent: dom.KeyboardEvent,
    MutationObserver: dom.MutationObserver,
    ResizeObserver: dom.ResizeObserver,
    getComputedStyle: dom.getComputedStyle.bind(dom),
    IS_REACT_ACT_ENVIRONMENT: true,
}))
    Object.defineProperty(globalThis, key, { configurable: true, writable: true, value });
const { act, useState } = await import("react");
const { createRoot } = await import("react-dom/client");
const { MemoryRouter, useLocation } = await import("react-router");
const { AdminGlobalSearch } = await import("../../src/pages/admin/components/admin-global-search");
const { PaginationBar } = await import("../../src/pages/admin/components/admin-ui");
afterAll(() => dom.happyDOM.abort());

function Page() {
    const location = useLocation();
    return (
        <>
            <AdminGlobalSearch
                entries={[
                    { path: "/admin/settings/email", label: "邮件服务", group: "系统设置", keywords: "SMTP" },
                    { path: "/admin/users", label: "用户管理", group: "用户与运营" },
                ]}
            />
            <output>{location.pathname}</output>
        </>
    );
}

test("搜索并点击跳转，输入被清空；无结果不会跳转；Enter 选择结果", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    try {
        await act(async () =>
            root.render(
                <MemoryRouter initialEntries={["/admin"]}>
                    <Page />
                </MemoryRouter>,
            ),
        );
        const input = host.querySelector<HTMLInputElement>('[aria-label="搜索后台页面"]')!;
        const type = async (value: string) => {
            await act(async () => {
                input.focus();
                Object.getOwnPropertyDescriptor(dom.HTMLInputElement.prototype, "value")!.set!.call(input, value);
                input.dispatchEvent(new Event("input", { bubbles: true }));
            });
        };
        await type("smtp");
        const result = [...document.querySelectorAll<HTMLElement>(".ant-select-item-option")].find((item) => item.textContent?.includes("邮件服务"));
        expect(result).toBeDefined();
        await act(async () => result!.click());
        expect(host.querySelector("output")?.textContent).toBe("/admin/settings/email");
        expect(input.value).toBe("");
        await type("没有这个功能");
        expect(document.body.textContent).toContain("未找到对应后台页面");
        await act(async () => input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", keyCode: 13, which: 13, bubbles: true })));
        await act(async () => input.dispatchEvent(new KeyboardEvent("keyup", { key: "Enter", keyCode: 13, bubbles: true })));
        expect(host.querySelector("output")?.textContent).toBe("/admin/settings/email");
        await type("用户");
        await act(async () => input.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", keyCode: 40, bubbles: true })));
        await act(async () => input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", keyCode: 13, which: 13, bubbles: true })));
        expect(host.querySelector("output")?.textContent).toBe("/admin/users");
    } finally {
        await act(async () => root.unmount());
        host.remove();
    }
});

test("公共分页受控切页，空数据不出现虚假的范围，单页默认隐藏", async () => {
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    function PagedList() {
        const [page, setPage] = useState(2);
        return (
            <>
                <PaginationBar current={page} pageSize={20} total={65} onChange={setPage} />
                <output>{page}</output>
            </>
        );
    }
    try {
        await act(async () => root.render(<PagedList />));
        expect(host.textContent).toContain("21–40 / 共 65 条");
        await act(async () => host.querySelector<HTMLButtonElement>(".ant-pagination-next button")!.click());
        expect(host.querySelector("output")?.textContent).toBe("3");
        expect(host.textContent).toContain("41–60 / 共 65 条");
        await act(async () => root.render(<PaginationBar current={1} pageSize={20} total={0} onChange={() => {}} alwaysShow />));
        expect(host.textContent).toContain("共 0 条");
        expect(host.querySelector<HTMLButtonElement>(".ant-pagination-next button")?.disabled).toBe(true);
        await act(async () => root.render(<PaginationBar current={1} pageSize={20} total={10} onChange={() => {}} />));
        expect(host.children.length).toBe(0);
    } finally {
        await act(async () => root.unmount());
        host.remove();
    }
});
