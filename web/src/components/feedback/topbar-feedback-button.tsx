import { useState, type ReactNode } from "react";
import { MessageSquarePlus } from "lucide-react";
import { useTranslation } from "react-i18next";

import { useUserFeedbackEnabled } from "@/lib/plugins/builtin/user-feedback";
import { FeedbackModal } from "./feedback-modal";
import { useUserStore } from "@/stores/use-user-store";

/** 原顶栏按钮与帮助菜单共用登录、插件开关和保留草稿的反馈弹窗。 */
export function TopbarFeedbackButton({ renderTrigger, afterClose }: { renderTrigger?: (open: (() => void) | undefined) => ReactNode; afterClose?: () => void }) {
    const { t } = useTranslation();
    const feedbackEnabled = useUserFeedbackEnabled();
    const user = useUserStore((state) => state.user);
    const enabled = Boolean(user) && feedbackEnabled;
    const [open, setOpen] = useState(false);

    if (!enabled && !renderTrigger) return null;

    return (
        <>
            {renderTrigger ? (
                renderTrigger(enabled ? () => setOpen(true) : undefined)
            ) : (
                <button type="button" className="app-workspace-topbar-feedback-pill" aria-label={t("account.feedback.buttonLabel")} title={t("account.feedback.buttonTitle")} onClick={() => setOpen(true)}>
                    <MessageSquarePlus aria-hidden="true" />
                    <span>{t("account.feedback.button")}</span>
                </button>
            )}
            {enabled ? <FeedbackModal open={open} onClose={() => setOpen(false)} afterClose={afterClose} /> : null}
        </>
    );
}
