import { useUserStore } from "@/stores/use-user-store";
import { Link } from "react-router";
import { ShieldAlert } from "lucide-react";
import { Card } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { AdminProvider } from "./admin-context";
import { AdminShell } from "./components/admin-shell";
import "./theme/admin-tokens.css";
import "./theme/admin-chrome.css";

export default function AdminPage() {
    const actor = useUserStore((state) => state.user);
    const hydrated = useUserStore((state) => state.hydrated);

    if (!hydrated) return null;
    if (actor?.role !== "admin") {
        return (
            <main data-admin-root className="admin-unauthorized dark">
                <Card className="admin-unauthorized-card">
                    <ShieldAlert className="size-8 text-muted-foreground" aria-hidden="true" />
                    <h1>无权限</h1>
                    <p>当前账号不是管理员，无法访问后台。</p>
                    <Button asChild variant="outline">
                        <Link to="/">返回创作台</Link>
                    </Button>
                </Card>
            </main>
        );
    }

    return (
        <AdminProvider>
            <AdminShell />
        </AdminProvider>
    );
}
