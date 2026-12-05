import { HardDrive, RefreshCw } from "lucide-react";
import { Progress } from "antd";
import { Link } from "react-router";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { useAccountFileStorageUsage } from "@/hooks/use-account-file-storage-usage";
import { accountStorageMeter } from "@/lib/account-storage-usage";
import { preloadWorkspaceRoute } from "@/lib/workspace-route-modules";

/** 顶栏只展示容量快照，额度、超额和只读判断沿用账户存储模型。 */
export function WorkspaceTopbarStorage() {
    const { t } = useTranslation();
    const query = useAccountFileStorageUsage();
    const meter = accountStorageMeter(query.data);
    const remaining = t("account.layout.storage.remaining", { size: meter.remainingLabel });
    const state = meter.state === "read_only" ? t("account.layout.storage.readOnly") : meter.state === "grace" ? t("account.layout.storage.over") : meter.full ? t("account.layout.storage.full") : "";
    const summary = query.data
        ? [t("account.layout.storage.used", { size: meter.usedLabel }), remaining, t("account.layout.storage.total", { size: meter.totalLabel }), state].filter(Boolean).join(" · ")
        : query.isError
          ? t("account.layout.storage.unavailable")
          : t("account.layout.storage.counting");

    return (
        <DropdownMenu>
            <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" className="studio-navigation-icon studio-storage" data-tone={state ? "critical" : meter.tone} aria-label={t("library.assets.storage.label")} title={summary} aria-busy={query.isPending}>
                    <HardDrive aria-hidden />
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="studio-navigation-menu studio-storage-menu" data-tone={state ? "critical" : meter.tone}>
                <DropdownMenuLabel>{t("library.assets.storage.title")}</DropdownMenuLabel>
                <div className="studio-storage-details" aria-live="polite">
                    {query.data ? (
                        <>
                            <div className="studio-storage-reading">
                                <span>{t("account.layout.storage.used", { size: meter.usedLabel })}</span>
                                <span>{meter.percentLabel}</span>
                            </div>
                            <div className="studio-storage-gauge">
                                <span aria-hidden>[</span>
                                <Progress
                                    percent={meter.percent}
                                    steps={24}
                                    showInfo={false}
                                    size="small"
                                    strokeColor="var(--studio-storage-ink)"
                                    railColor="var(--studio-line)"
                                    aria-label={t("account.layout.storage.progress")}
                                    styles={{ root: { flex: 1, minWidth: 0 }, body: { width: "100%" }, track: { flex: 1, borderRadius: 0 } }}
                                />
                                <span aria-hidden>]</span>
                            </div>
                            <div className="studio-storage-reading">
                                <span>{remaining}</span>
                                <span>{t("account.layout.storage.total", { size: meter.totalLabel })}</span>
                            </div>
                            {state ? <div className="studio-storage-state">{state}</div> : null}
                        </>
                    ) : (
                        <span>{summary}</span>
                    )}
                </div>
                {query.isError ? (
                    <DropdownMenuItem
                        className="studio-navigation-menu-item"
                        disabled={query.isFetching}
                        onSelect={(event) => {
                            event.preventDefault();
                            void query.refetch();
                        }}
                    >
                        <RefreshCw aria-hidden />
                        {t("account.layout.storage.retryLabel")}
                    </DropdownMenuItem>
                ) : null}
                <DropdownMenuSeparator />
                <DropdownMenuItem asChild className="studio-navigation-menu-item">
                    <Link to="/assets" onFocus={() => preloadWorkspaceRoute("/assets")} onPointerEnter={() => preloadWorkspaceRoute("/assets")}>
                        <HardDrive aria-hidden />
                        {t("nav.sidebar.assets")}
                    </Link>
                </DropdownMenuItem>
            </DropdownMenuContent>
        </DropdownMenu>
    );
}
