import { describe, expect, test } from "bun:test";
import { isSpatialWorkbenchPath, usesStudioNavigation } from "../src/lib/workspace-routes";

describe("product navigation ownership", () => {
    test("the homepage owns its navigation until a conversation starts", () => {
        for (const path of ["/", "/create"]) {
            expect(usesStudioNavigation(path, true)).toBe(false);
            expect(usesStudioNavigation(path, false)).toBe(true);
        }
    });

    test("product pages and nested workflows use the shared studio navigation", () => {
        for (const path of ["/canvas", "/skills", "/plugins", "/assets", "/tasks", "/projects/new", "/projects/project/e/episode", "/shortplays/project", "/settings", "/referral", "/ecommerce", "/toolbox/image", "/toolbox/video"]) {
            expect(usesStudioNavigation(path, true)).toBe(true);
            expect(usesStudioNavigation(path, false)).toBe(true);
        }
    });

    test("the canvas editor and admin keep their dedicated chrome", () => {
        for (const path of ["/canvas/project", "/canvas/project/edit", "/admin", "/admin/settings", "/login", "/register", "/settings-extra"]) {
            expect(usesStudioNavigation(path, false)).toBe(false);
        }
        expect(isSpatialWorkbenchPath("/canvas/project")).toBe(false);
        expect(isSpatialWorkbenchPath("/admin/settings")).toBe(false);
        expect(isSpatialWorkbenchPath("/settings")).toBe(true);
    });
});
