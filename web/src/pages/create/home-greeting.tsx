import { useEffect, useState } from "react";
import { Trans, useTranslation } from "react-i18next";

import { currentLocale, translate } from "@/i18n";
import { DEFAULT_LOCALE, matchAppLocale, type AppLocale } from "@/i18n/locales";
import { useUserStore } from "@/stores/use-user-store";

const TIME_GREETINGS = [
    { until: 5, key: "night" },
    { until: 9, key: "morning" },
    { until: 12, key: "lateMorning" },
    { until: 14, key: "noon" },
    { until: 18, key: "afternoon" },
    { until: 23, key: "evening" },
];

export function getHomeGreeting(now: Date, variation: number, locale: AppLocale = currentLocale()) {
    const period = TIME_GREETINGS.find((period) => now.getHours() < period.until)?.key ?? "night";
    const salutation = translate(`home.greeting.${period}.${variation < 0.5 ? "first" : "second"}`, { lng: locale });
    const weekday = new Intl.DateTimeFormat(locale, { weekday: locale === "zh-CN" ? "short" : "long" }).format(now);
    return {
        salutation,
        weekday,
        template: variation < 0.5 ? "home.greeting.standard" : "home.greeting.personal",
    };
}

function GreetingName({ name }: { name: string }) {
    return <span className="v0-home-greeting-name">{name}</span>;
}

export function HomeGreeting() {
    const { t, i18n } = useTranslation();
    const user = useUserStore((state) => state.user);
    const name = user?.displayName?.trim() || user?.username?.trim() || t("home.greeting.guest");
    const [now, setNow] = useState(() => new Date());
    const [variation] = useState(() => Math.random());
    const locale = matchAppLocale(i18n.resolvedLanguage || i18n.language) ?? DEFAULT_LOCALE;
    const greeting = getHomeGreeting(now, variation, locale);

    useEffect(() => {
        const refresh = () => setNow(new Date());
        const timer = window.setInterval(refresh, 60_000);
        window.addEventListener("focus", refresh);
        document.addEventListener("visibilitychange", refresh);
        return () => {
            window.clearInterval(timer);
            window.removeEventListener("focus", refresh);
            document.removeEventListener("visibilitychange", refresh);
        };
    }, []);

    return (
        <h1 className="mb-10 w-full text-center text-3xl leading-tight font-semibold tracking-tight break-words text-white [overflow-wrap:anywhere] sm:mb-12 sm:text-[36px]">
            <Trans t={t} i18nKey={greeting.template} values={{ weekday: greeting.weekday, salutation: greeting.salutation }} components={{ name: <GreetingName name={name} /> }} />
        </h1>
    );
}
