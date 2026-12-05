import { describe, expect, test } from "bun:test";

import { getAntThemeConfig, getWorkspaceAntThemeConfig } from "../src/lib/app-theme";
import { DEFAULT_CLASSIC_SKIN, duplicateSkinDefinition } from "../src/lib/skin-themes";
import { getIsolatedAdminAntTheme } from "../src/pages/admin/theme/admin-ant-theme";

describe("shared action colors and focus feedback", () => {
    for (const dark of [false, true]) {
        test(`classic solid tokens remain monochrome beneath the button fill adapter in ${dark ? "dark" : "light"} mode`, () => {
            const product = getAntThemeConfig(dark, DEFAULT_CLASSIC_SKIN);
            expect(product.components?.Button?.colorPrimary).toBe(dark ? "#f5f5f5" : "#171717");
        });

        test(`custom primary action states reach product in ${dark ? "dark" : "light"} mode`, () => {
            const skin = duplicateSkinDefinition(DEFAULT_CLASSIC_SKIN, ["classic"]);
            Object.assign(skin.tokens[dark ? "dark" : "light"], {
                primary: "#123456",
                primaryHover: "#234567",
                primaryActive: "#345678",
                primaryForeground: "#abcdef",
            });
            for (const theme of [getAntThemeConfig(dark, skin)]) {
                expect(theme.components?.Button).toMatchObject({
                    colorPrimary: "#123456",
                    colorPrimaryHover: "#234567",
                    colorPrimaryActive: "#345678",
                    primaryColor: "#abcdef",
                });
                expect(theme.token?.controlOutlineWidth).toBe(0);
                expect(theme.components?.Input?.activeShadow).toBe("none");
                expect(theme.components?.InputNumber?.activeShadow).toBe("none");
                expect(theme.components?.DatePicker?.activeShadow).toBe("none");
                expect(theme.components?.Select?.activeOutlineColor).toBe("transparent");
            }
        });
    }

    test("admin stays dark and monochrome independently of product skins", () => {
        const admin = getIsolatedAdminAntTheme();
        expect(admin.token).toMatchObject({ colorBgBase: "#171717", colorBgContainer: "#232323", colorPrimary: "#fafafa", controlOutlineWidth: 2, fontFamily: "var(--studio-font-sans)" });
        expect(admin.components?.Button).toMatchObject({ colorPrimary: "#fafafa", primaryColor: "#09090b" });
        expect(admin.components?.Switch?.colorPrimary).toBe("#22c55e");
        expect(admin.token?.colorError).toBe("#f87171");
    });
    test("workspace density overrides inherit action colors and shadow-free focus", () => {
        const theme = getWorkspaceAntThemeConfig();
        expect(theme.components?.Button?.colorPrimary).toBeUndefined();
        expect(theme.components?.Button?.primaryColor).toBeUndefined();
        expect(theme.components?.Input?.activeShadow).toBe("none");
    });

    test("product portals inherit studio surfaces while the editor theme stays independent", () => {
        const workspace = getWorkspaceAntThemeConfig();
        expect(workspace.token?.fontFamily).toBe("var(--studio-font-sans)");
        expect(workspace.components?.Modal?.colorBgElevated).toBe("var(--studio-raised)");
        expect(workspace.components?.Drawer?.colorBgElevated).toBe("var(--studio-raised)");
        const editor = getAntThemeConfig(true, DEFAULT_CLASSIC_SKIN);
        expect(editor.token?.fontFamily).not.toBe(workspace.token?.fontFamily);
        expect(editor.components?.Modal?.colorBgElevated).not.toBe(workspace.components?.Modal?.colorBgElevated);
    });
});
