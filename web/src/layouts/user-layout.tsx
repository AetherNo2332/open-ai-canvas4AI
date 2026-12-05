import { lazy, Suspense, useEffect, useLayoutEffect, useRef, type CSSProperties, type ReactNode } from "react";
import { useLocation } from "react-router";
import { ConfigProvider } from "antd";

import { AppWorkspaceShell } from "@/components/layout/app-top-nav";
import { useAgentPanelDock } from "@/components/canvas/use-agent-panel-dock";
import { cn } from "@/lib/utils";
import { isSpatialWorkbenchPath } from "@/lib/workspace-routes";
import { getWorkspaceAntThemeConfig } from "@/lib/app-theme";
import { preloadWorkspaceNavigationPages } from "@/lib/workspace-route-modules";
import { useGlobalAgentStore } from "@/stores/use-global-agent-store";
import { useCliTerminalStore } from "@/stores/use-cli-terminal-store";
import { useUserStore } from "@/stores/use-user-store";
import { GlobalAgentPanelBoundary } from "./global-agent-panel-boundary";
import { AgentPanelHost } from "@/components/agent/agent-panel-host";
import { closeAgentPanelSurface } from "@/stores/use-agent-panel-surface";
import "@/styles/workspace-product.css";
import "@/styles/workspace-menus.css";
import "@/styles/studio-theme.css";

const workspaceTheme = getWorkspaceAntThemeConfig();
// 画布调试 CLI 与 Agent 面板平行独立：只在画布 workspace 挂载，状态按画布分区。
const CanvasCliTerminalPanel = lazy(() => import("@/components/canvas/canvas-cli-terminal-panel").then((module) => ({ default: module.CanvasCliTerminalPanel })));
export default function UserLayout({ children }: { children: ReactNode }) {
    const { pathname } = useLocation();
    const adminWorkspace = pathname === "/admin" || pathname.startsWith("/admin/");
    const spatialWorkbench = isSpatialWorkbenchPath(pathname);
    const canvasEditor = /^\/canvas\/[^/]+(?:\/|$)/.test(pathname);
    const productWorkspace = !adminWorkspace && !canvasEditor;
    const userId = useUserStore((state) => (state.hydrated ? state.user?.id : undefined));
    // CLI 使用 Agent 面板同一份画布上下文：画布加载完成后才挂载，归属与 Agent 会话一致。
    const agentCanvasId = useGlobalAgentStore((state) => state.canvas?.canvasId);
    useLayoutEffect(() => () => closeAgentPanelSurface(), [userId]);
    // Agent 停靠在画布右侧时，工作区让出同样的宽度，画布、顶栏和角落控件都不被遮挡。
    const agentDock = useAgentPanelDock();
    const agentDocked = Boolean(userId) && canvasEditor && agentDock.active;
    // 告诉停靠判断当前是否在画布路由：画布加载或切换的空档沿用停靠形态，离开画布立即恢复浮动。
    const setAgentCanvasRoute = useGlobalAgentStore((state) => state.setCanvasRoute);
    useLayoutEffect(() => {
        setAgentCanvasRoute(canvasEditor);
    }, [canvasEditor, setAgentCanvasRoute]);
    const creationWorkspace = pathname === "/" || pathname === "/create";
    const wasCanvasEditorRef = useRef(canvasEditor);
    // 从画布编辑器回到创作首页时收起 Agent：画布里停靠在右侧的面板到首页会变成浮窗，挡住首页。
    // 只收起面板，对话和运行照常继续；在绘制前收起，首页不会先闪出浮窗。
    useLayoutEffect(() => {
        const leftCanvasEditor = wasCanvasEditorRef.current && !canvasEditor;
        wasCanvasEditorRef.current = canvasEditor;
        if (leftCanvasEditor && creationWorkspace) useGlobalAgentStore.getState().closeAgent();
    }, [canvasEditor, creationWorkspace]);
    // 登录后空闲预取侧栏页面代码，首次切换页面不再闪出加载提示。
    useEffect(() => {
        if (userId) preloadWorkspaceNavigationPages();
        else useCliTerminalStore.getState().reset();
    }, [userId]);

    useLayoutEffect(() => {
        // Ant Design 浮层挂载在 body，必须用路由级标记隔离用户工作台与画布编辑器、运营后台。
        document.body.classList.toggle("app-user-overlays", !adminWorkspace);
        document.body.classList.toggle("app-spatial-overlays", spatialWorkbench);
        document.body.classList.toggle("app-product-overlays", productWorkspace);
        return () => {
            document.body.classList.remove("app-user-overlays");
            document.body.classList.remove("app-spatial-overlays");
            document.body.classList.remove("app-product-overlays");
        };
    }, [adminWorkspace, spatialWorkbench, productWorkspace]);

    // 所有登录页面共用同一个面板实例：跨路由不卸载，对话、运行和事件流都不中断。
    const globalAgent = userId ? (
        <GlobalAgentPanelBoundary key={userId}>
            <AgentPanelHost userId={userId} />
        </GlobalAgentPanelBoundary>
    ) : null;

    if (adminWorkspace)
        return (
            <>
                {children}
                {globalAgent}
            </>
        );

    return (
        <ConfigProvider
            theme={productWorkspace ? workspaceTheme : undefined}
            select={productWorkspace ? { classNames: { popup: { root: "workspace-quiet-popup" } } } : undefined}
            dropdown={productWorkspace ? { classNames: { root: "workspace-quiet-popup" } } : undefined}
            popover={productWorkspace ? { classNames: { root: "workspace-quiet-popup" } } : undefined}
        >
            <div
                className={cn("app-user-workspace h-dvh overflow-hidden text-foreground", spatialWorkbench && "app-spatial-workspace", productWorkspace && "app-product-workspace")}
                // --agent-dock-width 供导演台等全屏层让出停靠栏（见 canvas-cloud-agent.css）。
                style={agentDocked ? ({ paddingRight: agentDock.width, "--agent-dock-width": `${agentDock.width}px` } as CSSProperties) : undefined}
                data-agent-docked={agentDocked || undefined}
            >
                <AppWorkspaceShell>{children}</AppWorkspaceShell>
            </div>
            {globalAgent}
            {userId && agentCanvasId && pathname.replace(/\/$/, "") === `/canvas/${encodeURIComponent(agentCanvasId)}` ? (
                <Suspense fallback={null}>
                    <CanvasCliTerminalPanel key={`${userId}:${agentCanvasId}`} canvasId={agentCanvasId} workspaceKey={`${userId}:${agentCanvasId}`} />
                </Suspense>
            ) : null}
        </ConfigProvider>
    );
}
