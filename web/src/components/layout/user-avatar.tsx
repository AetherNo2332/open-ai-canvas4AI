import { Bot, Camera, Cat, Clapperboard, Rabbit, Rocket, Sparkles, type LucideIcon } from "lucide-react";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { cn } from "@/lib/utils";
import { isDefaultUserAvatarID, type DefaultUserAvatarID } from "@/lib/default-user-avatars";
import { resolveUserAvatarURL } from "@/lib/user-avatar-url";
import { apiBaseURL } from "@/services/api/request";
import type { LocalUser } from "@/stores/use-user-store";

const defaultAvatarIcons: Record<Exclude<DefaultUserAvatarID, "person">, LucideIcon> = {
    director: Clapperboard,
    camera: Camera,
    cat: Cat,
    rabbit: Rabbit,
    robot: Bot,
    rocket: Rocket,
    sparkles: Sparkles,
};

export function UserAvatar({ user, className, fallbackClassName, iconClassName }: { user: LocalUser; className?: string; fallbackClassName?: string; iconClassName?: string }) {
    const avatarUrl = user.avatarMode === "default" ? "" : resolveUserAvatarURL(user.avatarUrl, apiBaseURL);
    const DefaultAvatarIcon = user.avatarMode === "default" && isDefaultUserAvatarID(user.avatarPreset) && user.avatarPreset !== "person" ? defaultAvatarIcons[user.avatarPreset] : undefined;
    const name = user.displayName?.trim() || user.username.trim();

    return (
        <Avatar aria-hidden className={cn("shrink-0 overflow-hidden", className)}>
            {avatarUrl ? <AvatarImage src={avatarUrl} alt="" referrerPolicy="no-referrer" /> : null}
            <AvatarFallback className={fallbackClassName}>{DefaultAvatarIcon ? <DefaultAvatarIcon className={cn("size-4", iconClassName)} aria-hidden /> : Array.from(name)[0]}</AvatarFallback>
        </Avatar>
    );
}
