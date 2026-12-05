import { useEffect, useMemo, useState } from "react";
import { Button, Popconfirm } from "antd";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import { History, MessageSquarePlus, Pin, PinOff, Trash2, X } from "lucide-react";
import { markdownPlainText } from "@/lib/markdown-plain-text";
import { cn } from "@/lib/utils";
import type { CanvasTheme } from "@/lib/agent/theme";
import type { AgentConversationRecord } from "@/services/agent/conversation-types";

/** 会话抽屉专用断点：与 Agent 窗口自身的 640px compact 布局无关。 */
const SESSION_DRAWER_MAX_WIDTH = 1024;

export function useAgentSessionDrawerNarrow() {
    const [narrow, setNarrow] = useState(() => typeof window !== "undefined" && window.innerWidth < SESSION_DRAWER_MAX_WIDTH);
    useEffect(() => {
        if (typeof window.matchMedia !== "function") return;
        const query = window.matchMedia(`(max-width: ${SESSION_DRAWER_MAX_WIDTH - 1}px)`);
        const update = () => setNarrow(query.matches);
        update();
        query.addEventListener("change", update);
        return () => query.removeEventListener("change", update);
    }, []);
    return narrow;
}

/** 置顶只存在本地记录的 adapterData 中，不参与后端 binding / 请求契约。 */
export function conversationPinned(conversation: AgentConversationRecord) {
    return conversation.adapterData?.pinned === true;
}

export function orderAgentConversations(conversations: AgentConversationRecord[]) {
    return [...conversations].sort((a, b) => {
        const pinnedA = conversationPinned(a) ? 1 : 0;
        const pinnedB = conversationPinned(b) ? 1 : 0;
        if (pinnedA !== pinnedB) return pinnedB - pinnedA;
        // 有 run 的会话按末次 run 创建时间倒序；没有 run 的按会话创建时间升序稳定排列。
        const runAtA = a.runs?.at(-1)?.createdAt || a.run?.createdAt || "";
        const runAtB = b.runs?.at(-1)?.createdAt || b.run?.createdAt || "";
        if (runAtA !== runAtB) return runAtB.localeCompare(runAtA);
        return a.createdAt.localeCompare(b.createdAt);
    });
}

export type AgentSessionListProps = {
    conversations: AgentConversationRecord[];
    activeConversationId: string;
    theme: CanvasTheme;
    onNew: () => void;
    onOpen: (conversation: AgentConversationRecord) => void;
    onDelete: (id: string) => void;
    onTogglePin: (id: string) => void;
    onClose?: () => void;
};

function truncateConversationPreview(value: string, max = 96) {
    const compact = markdownPlainText(value);
    return compact.length > max ? `${compact.slice(0, max)}…` : compact || "尚未发送消息";
}

function AgentSessionList({ conversations, activeConversationId, theme, onNew, onOpen, onDelete, onTogglePin, onClose }: AgentSessionListProps) {
    const ordered = useMemo(() => orderAgentConversations(conversations), [conversations]);
    return (
        <>
            <div className="canvas-agent-session-toolbar flex shrink-0 items-center gap-1 p-1.5">
                <span className="min-w-0 flex-1 truncate text-sm font-semibold">会话</span>
                <Button type="text" shape="circle" icon={<MessageSquarePlus className="size-4" />} onClick={onNew} aria-label="新建对话" title="新建对话" />
                {onClose ? <Button type="text" shape="circle" icon={<X className="size-4" />} onClick={onClose} aria-label="关闭会话列表" title="关闭会话列表" /> : null}
            </div>
            <div className="canvas-agent-session-scroll thin-scrollbar min-h-0 min-w-0 flex-1 overflow-y-auto px-1 py-2">
                {ordered.length ? (
                    <div className="space-y-1">
                        {ordered.map((conversation) => {
                            const preview = truncateConversationPreview(conversation.messages.at(-1)?.text || "尚未发送消息");
                            const active = conversation.id === activeConversationId;
                            const pinned = conversationPinned(conversation);
                            return (
                                <div
                                    key={conversation.id}
                                    className="canvas-agent-session-item flex w-full items-center rounded-lg px-1.5 py-2 text-left transition-colors"
                                    data-pinned={pinned ? "true" : undefined}
                                    style={{ background: active ? theme.toolbar.itemHover : "transparent", color: theme.node.text }}
                                >
                                    <button type="button" className="canvas-agent-session-open flex w-full min-w-0 items-center text-left" onClick={() => onOpen(conversation)} aria-current={active ? "page" : undefined}>
                                        <span className="canvas-agent-session-text min-w-0 flex-1">
                                            <span className="canvas-agent-session-title block truncate text-[13px] font-medium">{conversation.title}</span>
                                            <span className="canvas-agent-session-preview mt-0.5 block text-[11px] opacity-40" title={preview}>
                                                {preview}
                                            </span>
                                        </span>
                                    </button>
                                    <div className="canvas-agent-session-actions">
                                        <Button
                                            type="text"
                                            shape="circle"
                                            size="small"
                                            aria-pressed={pinned}
                                            aria-label={pinned ? `取消置顶 ${conversation.title}` : `置顶 ${conversation.title}`}
                                            title={pinned ? "取消置顶" : "置顶"}
                                            icon={pinned ? <PinOff className="size-3.5" /> : <Pin className="size-3.5" />}
                                            onClick={() => onTogglePin(conversation.id)}
                                            className={cn("canvas-agent-session-pin !size-7", pinned && "is-pinned")}
                                        />
                                        <Popconfirm
                                            title="删除这条会话？"
                                            description="会话及其消息将从当前业务范围移除，此操作不可撤销。"
                                            okText="删除"
                                            cancelText="取消"
                                            okButtonProps={{ danger: true }}
                                            onConfirm={() => onDelete(conversation.id)}
                                            getPopupContainer={(trigger) => trigger.closest<HTMLElement>(".canvas-agent-panel") ?? document.body}
                                        >
                                            <Button
                                                type="text"
                                                shape="circle"
                                                size="small"
                                                danger
                                                aria-label={`删除对话 ${conversation.title}`}
                                                title="删除对话"
                                                icon={<Trash2 className="size-3.5" />}
                                                className="canvas-agent-session-delete !size-7"
                                            />
                                        </Popconfirm>
                                    </div>
                                </div>
                            );
                        })}
                    </div>
                ) : (
                    <div className="flex h-full min-h-60 flex-col items-center justify-center text-center">
                        <History className="size-5 opacity-30" />
                        <div className="mt-3 text-sm font-medium">还没有会话</div>
                        <div className="mt-1 text-xs opacity-40">发送第一条消息后会自动保存</div>
                    </div>
                )}
            </div>
        </>
    );
}

/** 宽屏：会话列表常驻内联在对话区左侧。 */
export function AgentSessionSidebar(props: AgentSessionListProps) {
    return (
        <aside className="canvas-agent-session flex min-h-0 flex-col" data-canvas-no-zoom>
            <AgentSessionList {...props} />
        </aside>
    );
}

/** 窄屏：从左向右覆盖对话区的抽屉，点选会话后自动收起。 */
export function AgentSessionDrawer({ open, ...props }: AgentSessionListProps & { open: boolean }) {
    const reducedMotion = useReducedMotion();
    return (
        <AnimatePresence>
            {open ? (
                <motion.div
                    key="scrim"
                    className="canvas-agent-session-scrim"
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    exit={{ opacity: 0 }}
                    transition={{ duration: reducedMotion ? 0 : 0.18 }}
                    onClick={props.onClose}
                    aria-hidden="true"
                />
            ) : null}
            {open ? (
                <motion.aside
                    key="drawer"
                    className="canvas-agent-session-drawer flex min-h-0 flex-col"
                    data-canvas-no-zoom
                    initial={{ x: "-100%" }}
                    animate={{ x: 0 }}
                    exit={{ x: "-100%" }}
                    transition={{ duration: reducedMotion ? 0 : 0.24, ease: [0.16, 1, 0.3, 1] }}
                >
                    <AgentSessionList {...props} />
                </motion.aside>
            ) : null}
        </AnimatePresence>
    );
}
