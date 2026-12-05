import { Clapperboard, Film, History, Image, Images, MessageSquareText, PencilRuler, Plug, ShoppingBag, Sparkles, Video, type LucideIcon } from "lucide-react";

type NavigationFeature = "shortDramaEnabled" | "shortplayEnabled" | "pluginCenterEnabled" | "taskCenterEnabled" | "ecommerceEnabled" | "imageWorkbenchEnabled" | "videoWorkbenchEnabled";
type NavigationItem = { labelKey: string; icon: LucideIcon } & ({ to: string } | { action: "conversations" });
export type StudioNavigationGroup = { id: string; labelKey: string; items: NavigationItem[] };

export function getStudioNavigationGroups(features: Record<NavigationFeature, boolean>, hasConversations: boolean): StudioNavigationGroup[] {
    return [
        {
            id: "create",
            labelKey: "nav.groups.create",
            items: [
                { to: "/canvas", labelKey: "home.nav.canvas", icon: PencilRuler },
                ...(features.shortDramaEnabled ? [{ to: "/projects", labelKey: "nav.tools.projects", icon: Film }] : []),
                ...(features.shortplayEnabled ? [{ to: "/shortplays", labelKey: "nav.tools.shortplays", icon: Clapperboard }] : []),
            ],
        },
        {
            id: "tools",
            labelKey: "nav.groups.tools",
            items: [
                ...(features.ecommerceEnabled ? [{ to: "/ecommerce", labelKey: "nav.sidebar.ecommerce", icon: ShoppingBag }] : []),
                ...(features.imageWorkbenchEnabled ? [{ to: "/toolbox/image", labelKey: "nav.sidebar.toolboxImage", icon: Image }] : []),
                ...(features.videoWorkbenchEnabled ? [{ to: "/toolbox/video", labelKey: "nav.sidebar.toolboxVideo", icon: Video }] : []),
            ],
        },
        {
            id: "resources",
            labelKey: "nav.groups.resources",
            items: [
                { to: "/skills", labelKey: "nav.sidebar.skills", icon: Sparkles },
                ...(features.pluginCenterEnabled ? [{ to: "/plugins", labelKey: "nav.sidebar.plugins", icon: Plug }] : []),
                { to: "/assets", labelKey: "nav.sidebar.assets", icon: Images },
            ],
        },
        {
            id: "history",
            labelKey: "nav.groups.history",
            items: [...(features.taskCenterEnabled ? [{ to: "/tasks", labelKey: "home.nav.history", icon: History }] : []), ...(hasConversations ? [{ action: "conversations" as const, labelKey: "home.nav.conversations", icon: MessageSquareText }] : [])],
        },
    ].filter((group) => group.items.length > 0);
}

export function isStudioNavigationActive(pathname: string, to: string) {
    return pathname === to || pathname.startsWith(`${to}/`);
}
