import { InputNumber } from "antd";
import { Bell, Globe2, Image, Moon, Volume2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { TextureButton } from "@/components/ui/texture-button";
import { SettingsRow } from "@/components/ui/product/settings-row";
import { switchLocale } from "@/i18n";
import { SUPPORTED_LOCALES, type AppLocale } from "@/i18n/locales";
import { playGenerationSuccessSound } from "@/services/notification-sound";
import { defaultConfig, useConfigStore } from "@/stores/use-config-store";
import { useLocaleStore } from "@/stores/use-locale-store";
import { useNotificationPreferencesStore } from "@/stores/use-notification-preferences-store";

/** 偏好设置：外观与语言、通知、画布生成默认值。前两组只保存在本设备，生成默认值随账号保存。 */
export function PreferencesPane() {
    const { t } = useTranslation();
    const locale = useLocaleStore((state) => state.locale);
    const config = useConfigStore((state) => state.config);
    const updateConfig = useConfigStore((state) => state.updateConfig);
    const generationNotice = useNotificationPreferencesStore((state) => state.generationNotice);
    const generationSound = useNotificationPreferencesStore((state) => state.generationSound);
    const setGenerationNotice = useNotificationPreferencesStore((state) => state.setGenerationNotice);
    const setGenerationSound = useNotificationPreferencesStore((state) => state.setGenerationSound);

    return (
        <>
            <header className="settings-pane-header">
                <div className="min-w-0">
                    <h2>{t("settings.preferences.title")}</h2>
                    <p>{t("settings.preferences.description")}</p>
                </div>
            </header>
            <div className="settings-preferences">
                <Card className="settings-card">
                    <CardHeader className="settings-preference-heading">
                        <CardTitle role="heading" aria-level={3}>
                            <Globe2 aria-hidden />
                            {t("settings.preferences.interface")}
                        </CardTitle>
                        <CardDescription>{t("settings.preferences.interfaceDescription")}</CardDescription>
                    </CardHeader>
                    <CardContent>
                        <SettingsRow
                            label={t("settings.preferences.theme")}
                            control={
                                <Badge variant="outline" className="settings-theme-badge">
                                    <Moon className="size-3.5" aria-hidden />
                                    {t("settings.preferences.themeDark")}
                                </Badge>
                            }
                        />
                        <SettingsRow
                            label={t("language.label")}
                            description={t("language.description")}
                            control={
                                <Select value={locale} onValueChange={(value) => switchLocale(value as AppLocale)}>
                                    <SelectTrigger aria-label={t("language.selectLabel")} className="settings-language-select">
                                        <SelectValue />
                                    </SelectTrigger>
                                    <SelectContent position="popper" align="end">
                                        {SUPPORTED_LOCALES.map((item) => (
                                            <SelectItem key={item.code} value={item.code}>
                                                <span lang={item.code}>{item.label}</span>
                                                <span className="text-muted-foreground">{item.english}</span>
                                            </SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                            }
                        />
                    </CardContent>
                </Card>
                <Card className="settings-card">
                    <CardHeader className="settings-preference-heading">
                        <CardTitle role="heading" aria-level={3}>
                            <Bell aria-hidden />
                            {t("settings.preferences.notifications")}
                        </CardTitle>
                        <CardDescription>{t("settings.preferences.notificationsDescription")}</CardDescription>
                    </CardHeader>
                    <CardContent>
                        <SettingsRow
                            label={t("settings.preferences.generationNotice")}
                            description={t("settings.preferences.generationNoticeDescription")}
                            control={<Switch checked={generationNotice} onCheckedChange={setGenerationNotice} aria-label={t("settings.preferences.generationNotice")} />}
                        />
                        <SettingsRow
                            label={t("settings.preferences.generationSound")}
                            description={t("settings.preferences.generationSoundDescription")}
                            control={
                                <span className="settings-sound-controls">
                                    <TextureButton variant="secondary" size="sm" className="w-auto" innerClassName="gap-1.5" onClick={() => playGenerationSuccessSound()}>
                                        <Volume2 aria-hidden className="size-3.5" />
                                        {t("settings.preferences.previewSound")}
                                    </TextureButton>
                                    <Switch checked={generationNotice && generationSound} disabled={!generationNotice} onCheckedChange={setGenerationSound} aria-label={t("settings.preferences.generationSound")} />
                                </span>
                            }
                        />
                    </CardContent>
                </Card>
                <Card className="settings-card">
                    <CardHeader className="settings-preference-heading">
                        <CardTitle role="heading" aria-level={3}>
                            <Image aria-hidden />
                            {t("settings.preferences.canvas")}
                        </CardTitle>
                        <CardDescription>{t("settings.preferences.canvasDescription")}</CardDescription>
                    </CardHeader>
                    <CardContent>
                        <SettingsRow
                            label={t("settings.preferences.imageCount")}
                            control={
                                <InputNumber
                                    min={1}
                                    max={15}
                                    precision={0}
                                    aria-label={t("settings.preferences.imageCount")}
                                    className="w-full"
                                    value={Number(config.canvasImageCount)}
                                    onChange={(value) => updateConfig("canvasImageCount", normalizeImageCount(String(value ?? defaultConfig.canvasImageCount)))}
                                />
                            }
                            controlClassName="w-24"
                        />
                    </CardContent>
                </Card>
            </div>
        </>
    );
}

function normalizeImageCount(value: string) {
    return String(Math.max(1, Math.min(15, Math.floor(Math.abs(Number(value)) || Number(defaultConfig.canvasImageCount)))));
}
