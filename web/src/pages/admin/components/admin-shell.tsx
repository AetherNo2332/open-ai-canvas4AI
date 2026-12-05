import { ConfigProvider } from "antd";
import { Collapsible } from "radix-ui";
import {
    Activity,
    ArrowLeft,
    BarChart3,
    BellRing,
    BookMarked,
    Bot,
    ChevronDown,
    Menu,
    CloudUpload,
    Coins,
    CreditCard,
    Crown,
    Database,
    FileClock,
    Gift,
    HardDrive,
    Home,
    Inbox,
    KeyRound,
    Layers3,
    LogIn,
    MailSearch,
    Mail,
    Megaphone,
    MessageSquareText,
    Paintbrush,
    Palette,
    PersonStanding,
    PlugZap,
    RadioTower,
    RefreshCw,
    Settings2,
    Shapes,
    ShieldAlert,
    ShieldCheck,
    Sparkles,
    TicketCheck,
    ToggleLeft,
    UsersRound,
    Wand2,
} from "lucide-react";
import { Suspense, useEffect, useId, useState, type ReactNode } from "react";
import { Link, NavLink, Outlet, useLocation } from "react-router";

import { AppChangelogButton } from "@/components/layout/app-changelog-modal";
import { AppFeedbackProvider } from "@/components/layout/app-feedback";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/layout/user-avatar";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { useUserStore } from "@/stores/use-user-store";
import { useAppearanceStore } from "@/stores/use-appearance-store";
import { getIsolatedAdminAntTheme } from "../theme/admin-ant-theme";
import { AdminTooltip } from "../ui/controls";
import { AdminDrawer } from "../ui/overlays";
import { AdminGlobalSearch } from "./admin-global-search";
import { preloadAdminPages } from "../admin-page-loader";
import "@/styles/admin-ui.css";
import "../theme/admin-tokens.css";
import "../theme/admin-chrome.css";

type AdminNavigationItem = {
    path: string;
    label: string;
    keywords?: string;
    icon: ReactNode;
};

type AdminNavigationGroup = { key: string; label: string; items: AdminNavigationItem[] };

// 一个页面一个入口，按管理员的工作对象分组：先看运行状况，再处理用户与钱，再管模型供给，最后是低频的平台配置。
const adminNavigation: AdminNavigationGroup[] = [
    {
        key: "overview",
        label: "运营监控",
        items: [
            { path: "/admin", keywords: "统计 仪表盘 收入 使用量 dashboard analytics", label: "运行总览", icon: <BarChart3 className="size-4" /> },
            { path: "/admin/logs", keywords: "请求 日志 错误 调用 计费 退款", label: "请求明细", icon: <FileClock className="size-4" /> },
            { path: "/admin/login-logs", keywords: "登录 记录 IP 安全", label: "登录日志", icon: <LogIn className="size-4" /> },
            { path: "/admin/email-logs", keywords: "邮件 发送 记录 验证码", label: "邮件记录", icon: <MailSearch className="size-4" /> },
            { path: "/admin/settings/system-performance", keywords: "性能 监控 CPU 内存 缓存 队列", label: "系统性能", icon: <Activity className="size-4" /> },
        ],
    },
    {
        key: "users",
        label: "用户与运营",
        items: [
            { path: "/admin/users", keywords: "账号 用户 权限 封禁 密码", label: "用户管理", icon: <UsersRound className="size-4" /> },
            { path: "/admin/user-groups", keywords: "用户组 倍率 VIP 定价", label: "用户分组", icon: <Crown className="size-4" /> },
            { path: "/admin/credit-operations", keywords: "积分 余额 账务 退款", label: "积分运营", icon: <Coins className="size-4" /> },
            { path: "/admin/payments", keywords: "支付 充值 订单 商品 支付宝 微信", label: "支付充值", icon: <CreditCard className="size-4" /> },
            { path: "/admin/redemption-codes", keywords: "兑换码 激活码 充值", label: "兑换码", icon: <TicketCheck className="size-4" /> },
            { path: "/admin/referral", keywords: "推广 邀请 佣金 返佣", label: "推广中心", icon: <Gift className="size-4" /> },
            { path: "/admin/announcements", keywords: "公告 更新 弹窗", label: "系统公告", icon: <BellRing className="size-4" /> },
            { path: "/admin/banner-announcements", keywords: "通知 横幅", label: "常驻通知", icon: <Megaphone className="size-4" /> },
            { path: "/admin/feedbacks", keywords: "反馈 工单 建议 问题", label: "用户反馈", icon: <Inbox className="size-4" /> },
            { path: "/admin/agent-lessons", keywords: "Agent 记忆 经验", label: "Agent 记忆", icon: <BookMarked className="size-4" /> },
        ],
    },
    {
        key: "models",
        label: "模型与渠道",
        items: [
            { path: "/admin/channels", keywords: "渠道 模型 API Key 密钥 上游 定价 协议", label: "渠道与模型", icon: <RadioTower className="size-4" /> },
            { path: "/admin/models", keywords: "前台模型 逻辑模型 能力", label: "前台模型", icon: <Layers3 className="size-4" /> },
        ],
    },
    {
        key: "creation",
        label: "创作与扩展",
        items: [
            { path: "/admin/workbench-tools", keywords: "工作台 工具 首页", label: "工作台工具", icon: <Shapes className="size-4" /> },
            { path: "/admin/prompt-templates", keywords: "提示词 模板 分镜 prompt", label: "提示词模板", icon: <MessageSquareText className="size-4" /> },
            { path: "/admin/pose-library", keywords: "姿势 动作 pose", label: "姿势库", icon: <PersonStanding className="size-4" /> },
            { path: "/admin/settings/drawing-engine", keywords: "绘图 画板 引擎", label: "绘图工具", icon: <Paintbrush className="size-4" /> },
            { path: "/admin/settings/agent", keywords: "Agent 调度 子代理 联网 默认技能", label: "Agent（beta）", icon: <Bot className="size-4" /> },
            { path: "/admin/plugins", keywords: "插件 扩展 协议 plugin", label: "插件管理", icon: <PlugZap className="size-4" /> },
            { path: "/admin/skills", keywords: "技能 skill", label: "技能管理", icon: <Wand2 className="size-4" /> },
            { path: "/admin/skill-curation", keywords: "技能 分类 推荐", label: "技能分类", icon: <Sparkles className="size-4" /> },
            { path: "/admin/resources", keywords: "资源 文件 素材 存储 清理", label: "存储资源", icon: <Database className="size-4" /> },
        ],
    },
    {
        key: "ecommerce-agent",
        label: "电商 Agent",
        items: [
            { path: "/admin/ecommerce/agent", keywords: "电商 Agent 模型 配置", label: "电商 Agent 配置", icon: <Bot className="size-4" /> },
            { path: "/admin/ecommerce/library", keywords: "电商 知识 技能 品类", label: "知识与技能", icon: <Database className="size-4" /> },
        ],
    },
    {
        key: "settings",
        label: "系统设置",
        items: [
            { path: "/admin/settings/appearance", keywords: "站点 外观 品牌 主题 Logo 皮肤", label: "站点及外观", icon: <Palette className="size-4" /> },
            { path: "/admin/settings/features", keywords: "功能 开关 开放", label: "功能开放", icon: <ToggleLeft className="size-4" /> },
            { path: "/admin/settings/access", keywords: "登录 注册 验证码 认证", label: "登录与注册", icon: <ShieldCheck className="size-4" /> },
            { path: "/admin/settings/email", keywords: "邮件 SMTP 发信 邮箱", label: "邮件服务", icon: <Mail className="size-4" /> },
            { path: "/admin/settings/storage", keywords: "存储 OSS S3 对象存储 上传", label: "存储服务", icon: <HardDrive className="size-4" /> },
            { path: "/admin/settings/runtime-policy", keywords: "资源 策略 并发 限流 配额 worker", label: "资源与策略", icon: <Settings2 className="size-4" /> },
            { path: "/admin/settings/ark-private-assets", keywords: "方舟 素材库 火山", label: "方舟素材库", icon: <CloudUpload className="size-4" /> },
            { path: "/admin/settings/third-party", keywords: "第三方 参数 配置 密钥 LibTV", label: "第三方参数配置", icon: <KeyRound className="size-4" /> },
            { path: "/admin/settings/response-interception", keywords: "模型 响应 拦截 敏感词 过滤", label: "模型响应拦截", icon: <ShieldAlert className="size-4" /> },
            { path: "/admin/settings/system-update", keywords: "系统 更新 升级 版本 部署", label: "系统更新", icon: <RefreshCw className="size-4" /> },
        ],
    },
];

function isAdminNavigationPath(pathname: string, navigationPath: string) {
    if (navigationPath === "/admin") {
        return pathname === navigationPath;
    }
    return pathname === navigationPath || pathname.startsWith(`${navigationPath}/`);
}

function findAdminNavigation(pathname: string) {
    for (const group of adminNavigation) {
        const item = group.items.find((candidate) => isAdminNavigationPath(pathname, candidate.path));
        if (item) return { group, item };
    }
    return undefined;
}

// v2：从“全部展开”改为默认只展开当前所在分组，菜单更紧凑。
const expandedGroupsStorageKey = "admin-nav-expanded-groups-v2";

function readExpandedGroups(currentGroupKey?: string): Set<string> {
    const fallback = new Set(currentGroupKey ? [currentGroupKey] : []);
    if (typeof window === "undefined") return fallback;
    try {
        const saved = JSON.parse(window.localStorage.getItem(expandedGroupsStorageKey) || "null") as string[] | null;
        return Array.isArray(saved) ? new Set(saved) : fallback;
    } catch {
        return fallback;
    }
}

function adminPopupContainer(node?: HTMLElement) {
    return document.getElementById("admin-root") || node?.closest("[data-admin-root]") || document.body;
}

export function AdminShell() {
    const location = useLocation();
    const searchEntries = adminNavigation.flatMap((group) => group.items.map((item) => ({ path: item.path, label: item.label, group: group.label, keywords: item.keywords })));
    const appearance = useAppearanceStore((state) => state.appearance);
    const [navigationOpen, setNavigationOpen] = useState(false);

    useEffect(() => setNavigationOpen(false), [location.pathname]);

    // 进入后台后空闲预取其他页面代码，切换菜单时不再出现加载白屏。
    useEffect(() => {
        preloadAdminPages();
    }, []);

    useEffect(() => {
        document.body.classList.add("admin-overlays");
        return () => document.body.classList.remove("admin-overlays");
    }, []);

    return (
        <ConfigProvider theme={getIsolatedAdminAntTheme()} getPopupContainer={(node) => adminPopupContainer(node)}>
            <AppFeedbackProvider>
                <main id="admin-root" data-admin-root className="admin-shell dark flex h-full min-h-0 overflow-hidden">
                    <aside className="admin-sidebar hidden shrink-0 flex-col overflow-hidden lg:flex">
                        <div className="admin-sidebar-search shrink-0">
                            <AdminGlobalSearch entries={searchEntries} />
                        </div>
                        <AdminNavigation />
                        <div className="admin-sidebar-footer shrink-0">
                            <AdminAccountMenu />
                            <AdminTooltip title={appearance.updates?.enabled ? "查看更新公告" : "查看更新日志"} placement="right">
                                <AppChangelogButton className="admin-changelog-button" showLabel showVersion label="更新日志" icon={<FileClock className="size-4" />} />
                            </AdminTooltip>
                        </div>
                    </aside>
                    <section className="admin-main flex min-w-0 flex-1 flex-col overflow-hidden">
                        <header className="admin-mobile-header flex lg:hidden">
                            <Button variant="ghost" size="icon-sm" className="admin-mobile-menu lg:hidden" aria-label="打开管理后台导航" onClick={() => setNavigationOpen(true)}>
                                <Menu />
                            </Button>
                            <span>管理后台</span>
                            <AdminAccountMenu iconOnly />
                        </header>
                        <Suspense
                            fallback={
                                <div className="p-8 text-sm" role="status">
                                    正在加载管理页面…
                                </div>
                            }
                        >
                            <Outlet />
                        </Suspense>
                    </section>
                    <AdminDrawer open={navigationOpen} onClose={() => setNavigationOpen(false)} placement="left" size={280} title="管理控制台" flush rootClassName="admin-navigation-drawer">
                        <div data-admin-root className="admin-navigation-panel">
                            <div className="admin-sidebar-search">
                                <AdminGlobalSearch entries={searchEntries} />
                            </div>
                            <AdminNavigation />
                        </div>
                    </AdminDrawer>
                </main>
            </AppFeedbackProvider>
        </ConfigProvider>
    );
}

export function AdminPageFrame({ title, description, actions, back, scroll = false, children }: { title: string; description?: string; actions?: ReactNode; back?: { label: string; onClick: () => void }; scroll?: boolean; children: ReactNode }) {
    return (
        <div className={cn("admin-page-root", scroll && "admin-page-root-scrollable")}>
            <div className={cn("admin-page-frame", scroll && "admin-page-frame-scrollable")}>
                <header className="admin-page-header flex shrink-0 flex-col sm:flex-row sm:items-center sm:justify-between">
                    <div className="flex min-w-0 items-center gap-2">
                        {back ? (
                            <AdminTooltip title={back.label}>
                                <Button variant="outline" size="icon-sm" className="admin-icon-button shrink-0" aria-label={back.label} onClick={back.onClick}>
                                    <ArrowLeft className="size-4" />
                                </Button>
                            </AdminTooltip>
                        ) : null}
                        <div className="admin-page-title-block min-w-0">
                            <h1 className="admin-page-title">{title}</h1>
                            {description ? <p className="admin-page-description">{description}</p> : null}
                        </div>
                    </div>
                    {actions ? <div className="admin-page-actions flex shrink-0 flex-wrap items-center">{actions}</div> : null}
                </header>
                {children}
            </div>
        </div>
    );
}

function AdminAccountMenu({ iconOnly = false }: { iconOnly?: boolean }) {
    const user = useUserStore((state) => state.user);
    return (
        <DropdownMenu>
            <DropdownMenuTrigger asChild>
                <Button variant="ghost" className={cn("admin-account-trigger", iconOnly && "is-icon-only")} aria-label="管理员账户菜单">
                    {user ? <UserAvatar user={user} className="size-6" /> : null}
                    {!iconOnly ? <span className="truncate">{user?.displayName || user?.username || "管理员"}</span> : null}
                    {!iconOnly ? <ChevronDown className="ml-auto size-3.5" /> : null}
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="admin-account-menu">
                <DropdownMenuLabel>{user?.displayName || user?.username || "管理员"}</DropdownMenuLabel>
                <DropdownMenuSeparator />
                <DropdownMenuItem asChild>
                    <Link to="/settings?section=profile">
                        <Settings2 />
                        个人设置
                    </Link>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem asChild>
                    <Link to="/">
                        <Home />
                        返回创作台
                    </Link>
                </DropdownMenuItem>
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

function AdminNavigation() {
    const navigationId = useId();
    const location = useLocation();
    const groups = adminNavigation;
    const currentGroupKey = findAdminNavigation(location.pathname)?.group.key;
    const [expandedGroups, setExpandedGroups] = useState(() => readExpandedGroups(currentGroupKey));

    // 进入某个分组的页面时自动展开该组，避免当前页藏在折叠分组里。
    useEffect(() => {
        if (!currentGroupKey) return;
        setExpandedGroups((current) => (current.has(currentGroupKey) ? current : new Set([...current, currentGroupKey])));
    }, [currentGroupKey]);

    useEffect(() => {
        window.localStorage.setItem(expandedGroupsStorageKey, JSON.stringify([...expandedGroups]));
    }, [expandedGroups]);

    const toggleGroup = (key: string) =>
        setExpandedGroups((current) => {
            const next = new Set(current);
            if (next.has(key)) next.delete(key);
            else next.add(key);
            return next;
        });

    const renderItem = (item: AdminNavigationItem) => {
        const active = isAdminNavigationPath(location.pathname, item.path);
        return (
            <NavLink key={item.path} to={item.path} end={item.path === "/admin"} aria-current={active ? "page" : undefined} className={cn("admin-nav-link", active && "is-active")}>
                {item.icon}
                <span className="truncate">{item.label}</span>
            </NavLink>
        );
    };

    return (
        <nav className="admin-sidebar-nav thin-scrollbar flex-1 overflow-y-auto" aria-label="管理后台菜单">
            {groups.map((group) => {
                const expanded = expandedGroups.has(group.key);
                const panelId = `${navigationId}-admin-nav-group-${group.key}`;
                return (
                    <Collapsible.Root key={group.key} open={expanded} onOpenChange={() => toggleGroup(group.key)} className={cn("admin-nav-group", group.key === currentGroupKey && "is-current")}>
                        <Collapsible.Trigger asChild>
                            <Button variant="ghost" className="admin-nav-group-toggle" aria-expanded={expanded} aria-controls={panelId}>
                                <span>{group.label}</span>
                                <ChevronDown className={cn("admin-nav-group-chevron size-3.5", !expanded && "is-collapsed")} aria-hidden="true" />
                            </Button>
                        </Collapsible.Trigger>
                        <Collapsible.Content id={panelId} className="admin-nav-group-items">
                            {group.items.map(renderItem)}
                        </Collapsible.Content>
                    </Collapsible.Root>
                );
            })}
        </nav>
    );
}
