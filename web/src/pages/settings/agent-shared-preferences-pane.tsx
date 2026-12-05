import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, App, Button, Form, Input, Select, Skeleton } from "antd";
import { Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { getAgentSharedPreferences, saveAgentSharedPreferences, type AgentSharedPreferences } from "@/services/api/agent-shared-preferences";
import { ApiError } from "@/services/api/request";
import { useUserStore } from "@/stores/use-user-store";

function PreferenceForm({ preferences, onSave, onReload }: { preferences: AgentSharedPreferences; onSave: (draft: AgentSharedPreferences) => Promise<AgentSharedPreferences>; onReload: () => void }) {
    const { t } = useTranslation();
    const options = (values: string[]) => values.map((value) => ({ value, label: t(`settings.preferences.agentOutput.${value}`) }));
    const save = useMutation({ mutationFn: onSave });
    const conflict = save.error instanceof ApiError && save.error.reason === "agent_preferences_conflict";
    return (
        <Form className="settings-shared-form" layout="vertical" initialValues={preferences} onFinish={(values: Omit<AgentSharedPreferences, "revision">) => save.mutate({ ...values, revision: preferences.revision })}>
            <Form.Item name="language" label={t("settings.preferences.agentOutput.language")}>
                <Input maxLength={12} placeholder={t("settings.preferences.agentOutput.languagePlaceholder")} />
            </Form.Item>
            <Form.Item name="tone" label={t("settings.preferences.agentOutput.tone")}>
                <Select allowClear placeholder={t("settings.preferences.agentOutput.unset")} options={options(["neutral", "professional", "casual"])} />
            </Form.Item>
            <Form.Item name="verbosity" label={t("settings.preferences.agentOutput.verbosity")}>
                <Select allowClear placeholder={t("settings.preferences.agentOutput.unset")} options={options(["concise", "balanced", "detailed"])} />
            </Form.Item>
            <Form.Item name="format" label={t("settings.preferences.agentOutput.format")}>
                <Select allowClear placeholder={t("settings.preferences.agentOutput.unset")} options={options(["auto", "prose", "bullets"])} />
            </Form.Item>
            <div className="settings-shared-actions">
                {save.error && <Alert type="error" showIcon message={save.error.message} action={conflict ? <Button onClick={onReload}>{t("common.refresh")}</Button> : undefined} />}
                <Button htmlType="submit" type="primary" loading={save.isPending} disabled={conflict}>
                    {t("common.save")}
                </Button>
            </div>
        </Form>
    );
}

export function AgentSharedPreferencesPane() {
    const { t } = useTranslation();
    const userID = useUserStore((state) => state.user?.id);
    const queryClient = useQueryClient();
    const { message } = App.useApp();
    const queryKey = ["agent-shared-preferences", userID] as const;
    const query = useQuery({
        queryKey,
        queryFn: ({ signal }) => getAgentSharedPreferences(signal),
        enabled: Boolean(userID),
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
    });
    if (!userID) return null;
    if (query.isPending) return <Skeleton active />;
    if (!query.data) return <Alert type="error" message={query.error.message} action={<Button onClick={() => void query.refetch()}>{t("common.retry")}</Button>} />;
    const save = async (draft: AgentSharedPreferences) => {
        const saved = await saveAgentSharedPreferences(draft);
        queryClient.setQueryData(queryKey, saved);
        message.success(t("settings.preferences.agentOutput.saved"));
        return saved;
    };
    return (
        <Card className="settings-card settings-agent-card">
            <CardHeader className="settings-preference-heading">
                <CardTitle role="heading" aria-level={3}>
                    <Sparkles aria-hidden />
                    {t("settings.preferences.agentOutput.title")}
                </CardTitle>
                <CardDescription>{t("settings.preferences.agentOutput.description")}</CardDescription>
            </CardHeader>
            <CardContent>
                <PreferenceForm key={`${userID}:${query.data.revision}`} preferences={query.data} onSave={save} onReload={() => void query.refetch()} />
            </CardContent>
        </Card>
    );
}
