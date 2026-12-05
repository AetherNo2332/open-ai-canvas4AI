import { useState } from "react";
import { ChevronDown, Menu } from "lucide-react";
import { Collapsible } from "radix-ui";
import { Link } from "react-router";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { isStudioNavigationActive, type StudioNavigationGroup } from "./studio-navigation-items";

export function StudioNavigationMenu({
    groups,
    pathname,
    label,
    openLabel,
    translate,
    historyLabel,
    onOpenHistory,
}: {
    groups: StudioNavigationGroup[];
    pathname: string;
    label: string;
    openLabel: string;
    translate: (key: string) => string;
    historyLabel?: string;
    onOpenHistory?: () => void;
}) {
    const currentGroup = groups.find((group) => group.items.some((item) => "to" in item && isStudioNavigationActive(pathname, item.to)));
    const [expandedGroups, setExpandedGroups] = useState<string[]>([currentGroup?.id || "create"]);
    const renderItems = (group: StudioNavigationGroup) =>
        group.items.map((item) => {
            const Icon = item.icon;
            const content = (
                <>
                    <Icon className="size-4" />
                    <span>{"to" in item ? translate(item.labelKey) : historyLabel}</span>
                </>
            );
            return "to" in item ? (
                <DropdownMenuItem key={item.to} asChild className="studio-navigation-menu-item">
                    <Link to={item.to} aria-current={isStudioNavigationActive(pathname, item.to) ? "page" : undefined}>
                        {content}
                    </Link>
                </DropdownMenuItem>
            ) : (
                <DropdownMenuItem key={item.action} onSelect={onOpenHistory} className="studio-navigation-menu-item">
                    {content}
                </DropdownMenuItem>
            );
        });
    return (
        <nav className="studio-navigation-menus" aria-label={label}>
            <div className="studio-navigation-desktop">
                {groups.map((group) => (
                    <DropdownMenu key={group.id}>
                        <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="sm" className="studio-navigation-category" data-active={group.id === currentGroup?.id}>
                                {translate(group.labelKey)}
                                <ChevronDown className="size-3.5" />
                            </Button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="start" className="studio-navigation-menu dark" aria-label={translate(group.labelKey)}>
                            <DropdownMenuGroup>{renderItems(group)}</DropdownMenuGroup>
                        </DropdownMenuContent>
                    </DropdownMenu>
                ))}
            </div>
            <div className="studio-navigation-mobile">
                <DropdownMenu
                    onOpenChange={(open) => {
                        if (open && currentGroup) setExpandedGroups((current) => [...new Set([...current, currentGroup.id])]);
                    }}
                >
                    <DropdownMenuTrigger asChild>
                        <Button variant="ghost" size="icon-sm" aria-label={openLabel}>
                            <Menu className="size-4" />
                        </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="start" className="studio-navigation-menu studio-navigation-mobile-menu dark" aria-label={label}>
                        {groups.map((group) => (
                            <Collapsible.Root key={group.id} open={expandedGroups.includes(group.id)} onOpenChange={(open) => setExpandedGroups((current) => (open ? [...current, group.id] : current.filter((id) => id !== group.id)))}>
                                <Collapsible.Trigger asChild>
                                    <DropdownMenuItem className="studio-navigation-group-toggle" onSelect={(event) => event.preventDefault()}>
                                        {translate(group.labelKey)}
                                        <ChevronDown className="size-3.5" />
                                    </DropdownMenuItem>
                                </Collapsible.Trigger>
                                <Collapsible.Content>
                                    <DropdownMenuGroup>{renderItems(group)}</DropdownMenuGroup>
                                </Collapsible.Content>
                            </Collapsible.Root>
                        ))}
                    </DropdownMenuContent>
                </DropdownMenu>
            </div>
        </nav>
    );
}
