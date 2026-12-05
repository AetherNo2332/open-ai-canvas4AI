import { Link, useLocation } from "react-router";
import { useTranslation } from "react-i18next";
import { BrandLogoFrame } from "@/components/brand/brand-logo";
import { Button } from "@/components/ui/button";
import { getStudioNavigationGroups } from "./studio-navigation-items";
import { StudioNavigationMenu } from "./studio-navigation-menu";
import { WorkspaceAccountMenu } from "@/components/layout/workspace-account-menu";
import { LanguageMenu } from "@/components/layout/language-menu";
import { BannerAnnouncementsSlider } from "./banner-announcements-slider";
import { SystemAnnouncementCenter } from "./system-announcement-center";
import { WorkspaceTopbarStorage } from "./workspace-topbar-storage";
import { StudioHelpMenu } from "./studio-help-menu";
import { useAuthEntry } from "@/hooks/use-auth-entry";
import { useAppearanceStore } from "@/stores/use-appearance-store";
import { useUserStore } from "@/stores/use-user-store";
import "./studio-navigation.css";

export function StudioNavigation({ onHome, onOpenHistory, historyCount = 0, scrolled = true }: { onHome?: () => void; onOpenHistory?: () => void; historyCount?: number; scrolled?: boolean }) {
    const { t, i18n } = useTranslation();
    const { pathname } = useLocation();
    const { openAuth } = useAuthEntry();
    const brandName = useAppearanceStore((state) => state.appearance.brandName);
    const user = useUserStore((state) => state.user);
    const shortDramaEnabled = useUserStore((state) => state.features.shortDramaEnabled);
    const shortplayEnabled = useUserStore((state) => state.features.shortplayEnabled);
    const pluginCenterEnabled = useUserStore((state) => state.features.pluginCenterEnabled);
    const taskCenterEnabled = useUserStore((state) => state.features.taskCenterEnabled);
    const ecommerceEnabled = useUserStore((state) => state.features.ecommerceEnabled);
    const imageWorkbenchEnabled = useUserStore((state) => state.features.imageWorkbenchEnabled);
    const videoWorkbenchEnabled = useUserStore((state) => state.features.videoWorkbenchEnabled);
    const groups = getStudioNavigationGroups({ shortDramaEnabled, shortplayEnabled, pluginCenterEnabled, taskCenterEnabled, ecommerceEnabled, imageWorkbenchEnabled, videoWorkbenchEnabled }, Boolean(onOpenHistory));
    const historyLabel = onOpenHistory ? `${t("home.nav.conversations")}${historyCount ? ` (${historyCount.toLocaleString(i18n.resolvedLanguage || i18n.language)})` : ""}` : undefined;

    return (
        <header className="studio-navigation" data-scrolled={scrolled}>
            <BannerAnnouncementsSlider />
            <div className="studio-navigation-inner">
                <Link to="/" className="studio-navigation-brand" onClick={onHome}>
                    <BrandLogoFrame className="studio-navigation-logo" logoClassName="size-5 object-contain" fallback={<span className="studio-navigation-logo-glyph" aria-hidden="true" />} />
                    <span>{brandName?.trim() || "影策"}</span>
                </Link>
                <StudioNavigationMenu groups={groups} pathname={pathname} label={t("home.nav.main")} openLabel={t("home.nav.open")} translate={(key) => t(key)} historyLabel={historyLabel} onOpenHistory={onOpenHistory} />
                <div className="studio-navigation-account">
                    {user ? <WorkspaceTopbarStorage /> : null}
                    <StudioHelpMenu />
                    {user ? <SystemAnnouncementCenter userId={user.id} className="studio-navigation-icon" autoOpen /> : null}
                    <LanguageMenu className="studio-navigation-language" />
                    {user ? (
                        <WorkspaceAccountMenu />
                    ) : (
                        <>
                            <Button variant="outline" size="sm" onClick={() => openAuth({ view: "login", preferDialog: true })}>
                                {t("shell.login")}
                            </Button>
                            <Button size="sm" onClick={() => openAuth({ view: "register", preferDialog: true })}>
                                {t("auth.register.submit")}
                            </Button>
                        </>
                    )}
                </div>
            </div>
        </header>
    );
}
