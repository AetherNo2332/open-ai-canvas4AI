import { afterEach, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";

import { PreferencesPane } from "@/pages/settings/preferences-pane";
import { useLocaleStore } from "@/stores/use-locale-store";
import { useNotificationPreferencesStore } from "@/stores/use-notification-preferences-store";

const previousPreferences = useNotificationPreferencesStore.getState();
const previousLocale = useLocaleStore.getState().locale;

afterEach(() => {
    useNotificationPreferencesStore.setState(previousPreferences);
    useLocaleStore.getState().setLocale(previousLocale);
});

test("notification controls expose their initial preferences without changing saved values", () => {
    const initial = useNotificationPreferencesStore.getInitialState();
    const html = renderToStaticMarkup(<PreferencesPane />);
    const notice = html.match(/<button[^>]*aria-label="生成完成提醒"[^>]*>/)?.[0] ?? "";
    const sound = html.match(/<button[^>]*aria-label="提示音"[^>]*>/)?.[0] ?? "";
    expect(notice).toContain(`aria-checked="${initial.generationNotice}"`);
    expect(sound).toContain(`aria-checked="${initial.generationNotice && initial.generationSound}"`);
    expect(useNotificationPreferencesStore.getState()).toEqual(previousPreferences);
});

test("preference controls follow the interface language while theme remains fixed dark", () => {
    useLocaleStore.getState().setLocale("en-US");
    const html = renderToStaticMarkup(<PreferencesPane />);
    expect(html).toContain('role="combobox"');
    expect(html).toContain('aria-label="Choose interface language"');
    expect(html).toContain("Dark");
    expect(html).not.toContain("settings.preferences.");
    expect(html.match(/role="switch"/g)).toHaveLength(2);
});
