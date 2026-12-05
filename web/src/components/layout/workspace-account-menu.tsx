import { Popover } from "antd";
import { CircleUserRound } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { AuthLoginLink } from "@/components/auth/auth-login-link";
import { AppChangelogButton } from "@/components/layout/app-changelog-modal";
import { WorkspaceAccountCard } from "./workspace-account-card";
import { UserAvatar } from "./user-avatar";
import { UserGroupAvatarRing } from "./user-group-badge";
import { openWorkspaceWallet } from "@/lib/workspace-wallet";
import { useUserStore } from "@/stores/use-user-store";

/** 顶部与侧栏复用账户能力，顶部补充版本入口。 */
export function WorkspaceAccountMenu() {
    const user = useUserStore((state) => state.user);
    const hydrated = useUserStore((state) => state.hydrated);
    const [menuOpen, setMenuOpen] = useState(false);
    const { t } = useTranslation();
    if (!hydrated) {
        return <span className="size-9 animate-pulse rounded-[var(--r-md)] bg-foreground/[.06]" aria-hidden />;
    }

    return user ? (
        <>
            <Popover
                trigger="click"
                placement="bottomRight"
                arrow={false}
                rootClassName="workspace-account-popover"
                open={menuOpen}
                onOpenChange={setMenuOpen}
                content={
                    <div className="workspace-topbar-account-menu">
                        <WorkspaceAccountCard
                            onNavigate={() => setMenuOpen(false)}
                            onWallet={() => {
                                setMenuOpen(false);
                                openWorkspaceWallet();
                            }}
                        />

                        <div className="workspace-topbar-account-section">
                            <AppChangelogButton
                                className="flex h-8 w-full items-center gap-2 rounded px-2 text-[var(--fs-label)] text-foreground/58 hover:bg-surface-hover hover:text-foreground [&_svg]:size-3.5"
                                showLabel
                                showVersion
                                versionClassName="ml-auto text-[var(--fs-micro)] tabular-nums text-foreground/32"
                            />
                        </div>
                    </div>
                }
            >
                <button type="button" className="app-workspace-topbar-icon-button app-workspace-account-trigger" aria-label={t("shell.accountMenu")} title={user.displayName || user.username}>
                    <UserGroupAvatarRing>
                        <UserAvatar user={user} className="size-6" />
                    </UserGroupAvatarRing>
                </button>
            </Popover>
        </>
    ) : (
        <AuthLoginLink className="inline-flex items-center gap-2 px-2 text-xs text-foreground/55" aria-label={t("shell.login")} title={t("shell.login")}>
            <CircleUserRound className="size-5" />
            <span className="hidden sm:inline">{t("shell.guestShort")}</span>
        </AuthLoginLink>
    );
}
