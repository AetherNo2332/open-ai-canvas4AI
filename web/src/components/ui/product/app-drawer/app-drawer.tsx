import { Drawer, type DrawerProps } from "antd";
import type { CSSProperties } from "react";
import { cn } from "@/lib/utils";

// 产品侧栏壳：复用 AntD 焦点与生命周期，材质由 studio-theme.css 统一，可选 flush 去内边距。
export type AppDrawerProps = DrawerProps & {
    flush?: boolean;
};

export function AppDrawer({ flush = false, destroyOnHidden = true, styles, className, rootClassName, ...props }: AppDrawerProps) {
    const mergeResolvedStyles = (resolved: unknown) => {
        const base = resolved && typeof resolved === "object" ? (resolved as Record<string, unknown>) : {};
        if (!flush) return base;
        const body = base.body && typeof base.body === "object" ? (base.body as CSSProperties) : {};
        return { ...base, body: { ...body, padding: 0 } };
    };
    const mergedStyles = typeof styles === "function" ? (info: { props: DrawerProps }) => mergeResolvedStyles(styles(info)) : mergeResolvedStyles(styles);

    return <Drawer destroyOnHidden={destroyOnHidden} className={className} rootClassName={cn("studio-drawer", rootClassName)} {...props} styles={mergedStyles as DrawerProps["styles"]} />;
}
