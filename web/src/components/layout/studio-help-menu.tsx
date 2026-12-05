import { BookOpen, CircleHelp, MessageSquarePlus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useRef } from "react";

import { TopbarFeedbackButton } from "@/components/feedback/topbar-feedback-button";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";

export function StudioHelpMenu() {
    const { t } = useTranslation();
    const triggerRef = useRef<HTMLButtonElement>(null);
    return (
        <TopbarFeedbackButton
            afterClose={() => triggerRef.current?.focus()}
            renderTrigger={(openFeedback) => (
                <DropdownMenu modal={false}>
                    <DropdownMenuTrigger asChild>
                        <Button ref={triggerRef} variant="ghost" size="icon-sm" className="studio-navigation-icon" aria-label={t("settings.groups.support")} title={t("settings.groups.support")}>
                            <CircleHelp aria-hidden />
                        </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="studio-navigation-menu">
                        <DropdownMenuItem asChild className="studio-navigation-menu-item">
                            <a href="/docs" target="_blank" rel="noopener noreferrer">
                                <BookOpen aria-hidden />
                                {t("shell.documentation")}
                            </a>
                        </DropdownMenuItem>
                        {openFeedback ? (
                            <DropdownMenuItem className="studio-navigation-menu-item" onSelect={openFeedback}>
                                <MessageSquarePlus aria-hidden />
                                {t("account.feedback.button")}
                            </DropdownMenuItem>
                        ) : null}
                    </DropdownMenuContent>
                </DropdownMenu>
            )}
        />
    );
}
