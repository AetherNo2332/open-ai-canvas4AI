import type { ThemeConfig } from "antd";
import { theme as antdTheme } from "antd";

/** 固定深色的管理主题；编辑前台皮肤时不改变后台控件。 */
export function getIsolatedAdminAntTheme(): ThemeConfig {
    const text = "#fafafa";
    const textSecondary = "#a1a1aa";
    const canvas = "#171717";
    const surface = "#232323";
    const surfaceMuted = "#2b2b2b";
    const border = "#363636";
    const primary = "#fafafa";
    const primaryFg = "#09090b";
    const hover = "#e4e4e7";
    const active = "#d4d4d8";
    const danger = "#f87171";
    const success = "#4ade80";
    const warning = "#fbbf24";
    const info = "#60a5fa";
    const switchOn = "#22c55e";
    const switchOff = "#3f3f46";

    return {
        algorithm: antdTheme.darkAlgorithm,
        cssVar: { key: "admin-console-studio" },
        token: {
            fontFamily: "var(--studio-font-sans)",
            fontSize: 13,
            fontSizeSM: 12,
            borderRadius: 8,
            borderRadiusLG: 8,
            borderRadiusSM: 4,
            controlHeight: 34,
            controlHeightSM: 28,
            controlHeightLG: 40,
            lineWidth: 1,
            controlOutlineWidth: 2,
            colorPrimaryBg: surfaceMuted,
            colorPrimaryBgHover: "#393939",
            colorPrimary: primary,
            colorPrimaryHover: hover,
            colorPrimaryActive: active,
            colorText: text,
            colorTextSecondary: textSecondary,
            colorTextTertiary: textSecondary,
            colorBgBase: canvas,
            colorBgContainer: surface,
            colorBgElevated: surface,
            colorBgLayout: canvas,
            colorBorder: border,
            colorBorderSecondary: border,
            colorSuccess: success,
            colorWarning: warning,
            colorError: danger,
            colorInfo: info,
            colorLink: text,
            colorLinkHover: hover,
            boxShadow: "none",
            boxShadowSecondary: "var(--studio-overlay-shadow)",
            motionDurationFast: "0.15s",
            motionDurationMid: "0.15s",
            motionDurationSlow: "0.18s",
        },
        components: {
            // 表单与表格继续使用 AntD 的交互合同，只调整公共材质与密度。
            Button: {
                borderRadius: 8,
                borderRadiusSM: 8,
                borderRadiusLG: 8,
                fontWeight: 500,
                contentFontSize: 13,
                contentFontSizeSM: 12,
                contentFontSizeLG: 14,
                paddingInline: 12,
                paddingInlineSM: 8,
                paddingInlineLG: 16,
                iconGap: 6,
                onlyIconSize: 16,
                onlyIconSizeSM: 14,
                onlyIconSizeLG: 16,
                primaryShadow: "none",
                defaultShadow: "none",
                dangerShadow: "none",
                dangerColor: "var(--button-danger-fg)",
                colorPrimary: primary,
                colorPrimaryHover: hover,
                colorPrimaryActive: active,
                defaultBg: "var(--button-secondary-bg)",
                defaultColor: "var(--button-secondary-fg)",
                defaultBorderColor: "var(--button-secondary-border)",
                defaultHoverBg: "var(--button-secondary-hover-bg)",
                defaultHoverColor: "var(--button-secondary-fg)",
                defaultHoverBorderColor: "var(--button-secondary-hover-border)",
                defaultActiveBg: "var(--button-secondary-active-bg)",
                defaultActiveColor: "var(--button-secondary-fg)",
                defaultActiveBorderColor: "var(--button-secondary-hover-border)",
                defaultBgDisabled: "var(--button-secondary-bg)",
                textTextColor: "var(--button-ghost-fg)",
                textTextHoverColor: "var(--button-ghost-hover-fg)",
                textTextActiveColor: "var(--button-ghost-hover-fg)",
                textHoverBg: "var(--button-ghost-hover-bg)",
                colorFill: "var(--button-ghost-active-bg)",
                primaryColor: primaryFg,
            },
            Input: {
                borderRadius: 8,
                activeShadow: "none",
                paddingInline: 12,
                activeBg: surface,
                hoverBg: surface,
            },
            InputNumber: {
                borderRadius: 8,
                activeShadow: "none",
                activeBg: surface,
                hoverBg: surface,
            },
            Select: {
                borderRadius: 8,
                activeOutlineColor: "transparent",
                optionPadding: "7px 10px",
                optionSelectedBg: surfaceMuted,
                optionActiveBg: surfaceMuted,
            },
            DatePicker: {
                activeShadow: "none",
            },
            Switch: {
                colorPrimary: switchOn,
                colorPrimaryHover: switchOn,
                colorTextQuaternary: switchOff,
                colorTextTertiary: switchOff,
            },
            Table: {
                headerBg: surfaceMuted,
                headerColor: textSecondary,
                headerSplitColor: "transparent",
                borderColor: border,
                rowHoverBg: surfaceMuted,
                cellPaddingBlock: 6,
                cellPaddingBlockMD: 6,
                cellPaddingBlockSM: 4,
                cellPaddingInline: 12,
                cellPaddingInlineSM: 8,
            },
            Tabs: {
                horizontalItemPadding: "8px 0",
                itemColor: textSecondary,
                itemSelectedColor: text,
                inkBarColor: text,
            },
            Drawer: {
                colorBgElevated: surface,
                paddingLG: 16,
            },
            Modal: {
                borderRadiusLG: 12,
                contentBg: surface,
                headerBg: surface,
            },
            Tooltip: {
                borderRadius: 8,
                colorBgSpotlight: "#fafafa",
                colorTextLightSolid: "#09090b",
            },
            Dropdown: {
                borderRadiusLG: 12,
                controlItemBgHover: surfaceMuted,
                paddingBlock: 4,
            },
            Form: {
                itemMarginBottom: 14,
            },
            Segmented: {
                itemSelectedBg: surface,
                trackBg: surfaceMuted,
            },
            Card: {
                boxShadow: "none",
                boxShadowTertiary: "none",
            },
            Message: {
                borderRadiusLG: 12,
                contentPadding: "8px 14px",
            },
        },
    };
}
