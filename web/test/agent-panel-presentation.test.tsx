import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { AgentWelcome } from "@/components/canvas/canvas-agent-welcome";
import { AgentChatComposer } from "@/components/canvas/canvas-cloud-agent-chat-ui";
import { AgentMessageQueueList } from "@/components/canvas/canvas-agent-message-queue";
import type { AgentMessageQueue } from "@/services/api/agent";
import { AgentPanelHeader } from "@/components/agent/agent-panel-chrome";
import { agentPermissionVisual } from "@/components/agent/agent-panel-controls";
import { canvasThemes } from "@/lib/canvas-theme";
import { DEFAULT_CANVAS_APPEARANCE, agentCopy } from "@/lib/agent/agent-appearance";

const noop = () => {};

test("pending messages expose their first preview and accessible actions without expanding", () => {
    const queue: AgentMessageQueue = {
        conversationId: "test",
        canvasId: "test",
        revision: 1,
        paused: false,
        latestRunId: "test",
        items: [
            { id: "1", conversationId: "test", canvasId: "test", sequence: 1, revision: 1, mode: "queue", status: "queued", prompt: "先补充第二场", createdAt: "", updatedAt: "" },
            { id: "2", conversationId: "test", canvasId: "test", sequence: 2, revision: 1, mode: "queue", status: "queued", prompt: "再补充第三场", createdAt: "", updatedAt: "" },
        ],
    };
    const html = renderToStaticMarkup(<AgentMessageQueueList queue={queue} onEdit={async () => true} onPromote={async () => true} onRemove={async () => true} onResume={async () => true} onRetry={noop} />);
    expect(html).toContain("先补充第二场");
    expect(html).not.toContain("再补充第三场");
    expect(html).toContain('aria-expanded="false"');
    for (const label of ["编辑待发消息", "插队发送", "移除待发消息"]) expect(html).toContain(`aria-label="${label}"`);
});

test("queue items show the real failure reason instead of a generic placeholder", () => {
    const queue: AgentMessageQueue = {
        conversationId: "test",
        canvasId: "test",
        revision: 2,
        paused: false,
        latestRunId: "test",
        items: [{ id: "1", conversationId: "test", canvasId: "test", sequence: 1, revision: 2, mode: "queue", status: "queued", prompt: "先补充第二场", error: "积分不足，请补充额度", createdAt: "", updatedAt: "" }],
    };
    const html = renderToStaticMarkup(<AgentMessageQueueList queue={queue} onEdit={async () => true} onPromote={async () => true} onRemove={async () => true} onResume={async () => true} onRetry={noop} />);
    expect(html).toContain("积分不足，请补充额度");
    expect(html).toContain('title="积分不足，请补充额度"');
    expect(html).not.toContain("暂时无法发送");
});

test("Skills uses only an icon and active color while retaining its accessible count and dialog state", () => {
    const html = renderToStaticMarkup(
        <AgentPanelHeader
            theme={canvasThemes.dark}
            hasMessages
            statusLabel="运行中"
            statusColor="green"
            onNew={noop}
            onHistory={noop}
            onSettings={noop}
            onCollapse={noop}
            onExport={noop}
            exporting={false}
            skillsOpen
            selectedSkillCount={3}
            onSkills={noop}
        />,
    );
    const skillsButton = html.match(/<button\b[^>]*class="[^"]*\bagent-header-skills\b[^"]*"[^>]*>[\s\S]*?<\/button>/)?.[0];
    expect(skillsButton).toBeDefined();
    expect(skillsButton).toContain("lucide-sparkles");
    expect(skillsButton).toContain(`color:${canvasThemes.dark.accent.primary}`);
    expect(skillsButton).not.toContain("Skills(3)");
    expect(skillsButton).not.toContain("<span>Skills");
    expect(html).toContain('aria-label="打开 Skills 技能库，已启用 3 个"');
    expect(html).toContain('aria-expanded="true"');
    expect(html).toContain('aria-haspopup="dialog"');
    expect(html).toContain('aria-label="更多 Agent 操作"');
    expect(html).not.toContain('aria-label="导出 Agent 调试记录"');
});

test("welcome uses the independent assistant name without making canvas inventory the starting point", () => {
    const html = renderToStaticMarkup(<AgentWelcome appearance={{ ...DEFAULT_CANVAS_APPEARANCE, agentName: "我的<工作室>" }} onDraftPrompt={noop} />);
    expect(html).toContain("在这里，和我的&lt;工作室&gt;让灵感，慢慢成形");
    expect(html).not.toContain("2 个节点");
    expect(html).not.toContain("一起梳理当前画布");
    expect(html.match(/type="button"/g)).toHaveLength(3);
    expect(html).not.toContain('disabled=""');
});

test("all creative starting points are available in an empty canvas", () => {
    const html = renderToStaticMarkup(<AgentWelcome appearance={DEFAULT_CANVAS_APPEARANCE} onDraftPrompt={noop} />);
    expect(html).not.toContain('disabled=""');
    expect(html).toContain("规划一组镜头");
    expect(html).toContain("规划一组镜头");
    expect(html).not.toContain("生成前由你确认");
});

test("assistant template replacement treats names literally", () => {
    expect(agentCopy("{agentName} / {agentName}", "$&小鱼")).toBe("$&小鱼 / $&小鱼");
});

test("permission modes have distinct icons, not just distinct colors", () => {
    const icons = (["request_approval", "auto"] as const).map((mode) => {
        const Icon = agentPermissionVisual(mode).icon;
        return renderToStaticMarkup(<Icon />);
    });
    expect(new Set(icons).size).toBe(2);
    expect(icons[0]).toContain("lucide-shield-check");
    expect(icons[1]).toContain("lucide-sparkles");
});

test("cloud Agent starts in automatic approval mode", async () => {
    const source = await Bun.file(new URL("../src/components/agent/agent-panel.tsx", import.meta.url)).text();
    expect(source).toContain('useState<AgentPermissionMode>(capabilities.permissionModes.includes("auto") ? "auto"');
});

test("compact send button preserves empty-draft and sending guards", () => {
    for (const [prompt, sending, disabled] of [
        ["", false, true],
        ["故事灵感", false, false],
        ["故事灵感", true, true],
    ] as const) {
        const html = renderToStaticMarkup(<AgentChatComposer prompt={prompt} sending={sending} placeholder="聊聊想法" theme={canvasThemes.dark} onPromptChange={noop} onSubmit={noop} />);
        const button = html.match(/<button\b[^>]*class="agent-composer-send [^"]*"[^>]*>/)?.[0];
        expect(button).toBeDefined();
        expect(button).toContain("h-7");
        expect(button?.includes('disabled=""')).toBe(disabled);
        expect(button).not.toContain("box-shadow:");
    }
});
