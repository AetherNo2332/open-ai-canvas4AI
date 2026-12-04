package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	"yingce/backend/internal/skills"
)

type AgentConversationMessageRequest struct {
	Mode                    string            `json:"mode"`
	ExpectedRunID           string            `json:"expectedRunId"`
	ReplyToQuestionID       string            `json:"replyToQuestionId,omitempty"`
	InheritRunConfiguration bool              `json:"inheritRunConfiguration,omitempty"`
	Request                 CloudAgentRequest `json:"request"`
}
type AgentMessageReceipt struct {
	MessageID      string `json:"messageId"`
	ConversationID string `json:"conversationId"`
	Delivery       string `json:"delivery"`
	RunID          string `json:"runId,omitempty"`
	QueueRevision  int64  `json:"queueRevision"`
}
type AgentMessageQueueView struct {
	model.AgentConversationQueue
	LatestRunID string                     `json:"latestRunId"`
	Items       []model.AgentQueuedMessage `json:"items"`
}
type AgentQueuedMessageUpdate struct {
	Revision int64   `json:"revision"`
	Prompt   *string `json:"prompt,omitempty"`
	Action   string  `json:"action,omitempty"`
}
type AgentMessageQueueUpdate struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
}
type AgentUISetting = model.AgentUISetting

var errAgentQuestionAnswerPending = errors.New("当前问题已收到回答，请等待处理")
var errAgentQuestionStale = errors.New("问题已更新，请刷新后回答")

func agentMessageError(err error) error {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return kernel.NotFound("Agent 对话或待发消息不存在")
	case errors.Is(err, repository.ErrCloudAgentStaleParent):
		return &kernel.AppError{Status: 409, Code: 409, Reason: "agent_conversation_stale_parent", Message: err.Error()}
	case errors.Is(err, repository.ErrAgentMessageQuestionPending):
		return &kernel.AppError{Status: 409, Code: 409, Reason: "agent_question_pending", Message: err.Error()}
	case errors.Is(err, errAgentQuestionAnswerPending):
		return &kernel.AppError{Status: 409, Code: 409, Reason: "agent_question_answer_pending", Message: err.Error()}
	case errors.Is(err, errAgentQuestionStale):
		return &kernel.AppError{Status: 409, Code: 409, Reason: "agent_question_stale", Message: err.Error()}
	case errors.Is(err, repository.ErrCreationConflict):
		return creationConflict(err.Error())
	case errors.Is(err, repository.ErrAgentMessageQueueFull), errors.Is(err, repository.ErrAgentMessageStorageLimit):
		return QuotaExceeded(err.Error())
	default:
		return err
	}
}
func agentMessageReceipt(row *model.AgentQueuedMessage, q *model.AgentConversationQueue) *AgentMessageReceipt {
	delivery := row.Status
	if delivery == "dispatching" {
		delivery = "queued"
	}
	return &AgentMessageReceipt{MessageID: row.ID, ConversationID: row.ConversationID, Delivery: delivery, RunID: row.RunID, QueueRevision: q.Revision}
}
func (s *Service) requireAgentQueueOwner(userID, conversationID string) error {
	if userID == "" {
		return kernel.Unauthorized("请先登录")
	}
	if err := validateCloudAgentID(conversationID, "会话 ID", 80); err != nil {
		return err
	}
	owned, err := s.repo.AgentMessageConversationOwned(userID, conversationID)
	if err != nil {
		return err
	}
	if !owned {
		return kernel.NotFound("Agent 对话不存在")
	}
	return nil
}
func (s *Service) AgentMessageQueue(userID, conversationID string) (*AgentMessageQueueView, error) {
	if err := s.requireAgentQueueOwner(userID, conversationID); err != nil {
		return nil, err
	}
	var result *AgentMessageQueueView
	err := s.repo.WithAgentConversation(userID, conversationID, func(tx *repository.Repository, q *model.AgentConversationQueue, latest *model.CloudAgentExecution) error {
		rows, err := tx.AgentQueuedMessages(userID, conversationID)
		if err != nil {
			return err
		}
		result = &AgentMessageQueueView{AgentConversationQueue: *q, LatestRunID: latest.ID, Items: rows}
		return nil
	})
	return result, agentMessageError(err)
}
func (s *Service) SendAgentConversationMessage(userID, conversationID string, input AgentConversationMessageRequest) (*AgentMessageReceipt, error) {
	if err := s.requireAgentQueueOwner(userID, conversationID); err != nil {
		return nil, err
	}
	if err := normalizeAgentRequestScope(userID, &input.Request); err != nil {
		return nil, err
	}
	if input.Mode != "interject" && input.Mode != "queue" {
		return nil, BadAuthRequest("发送方式无效")
	}
	if err := validateAgentMessageRequest(&input); err != nil {
		return nil, err
	}
	if err := validateCloudAgentID(input.ExpectedRunID, "当前轮次", 80); err != nil {
		return nil, err
	}
	if input.ReplyToQuestionID != "" && (input.Mode != "interject" || validateCloudAgentID(input.ReplyToQuestionID, "问题标识", 160) != nil) {
		return nil, BadAuthRequest("问题回答关联无效")
	}
	policy, err := s.RuntimePolicy()
	if err != nil {
		return nil, err
	}
	definition, err := s.ResolveAgentDefinition(agentBusinessScope(input.Request).Type, input.Request.AgentDefinitionID)
	if err != nil {
		return nil, agentMessageError(err)
	}
	if _, err = s.authorizeAgentDefinition(definition, userID, input.Request); err != nil {
		return nil, agentMessageError(err)
	}
	fingerprintInput := input
	if agentBusinessScope(input.Request).Type == "canvas" {
		fingerprintInput.Request.Scope = nil
	}
	raw, err := json.Marshal(fingerprintInput)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	requestJSON, err := json.Marshal(input.Request)
	if err != nil {
		return nil, err
	}
	row := &model.AgentQueuedMessage{ID: "am" + strings.TrimPrefix(cloudAgentID(userID, input.Request.IdempotencyKey), "ag"), UserID: userID, CanvasID: input.Request.CanvasID, ConversationID: conversationID, IdempotencyKey: input.Request.IdempotencyKey, Fingerprint: hex.EncodeToString(digest[:]), Mode: input.Mode, RequestJSON: string(requestJSON), Prompt: input.Request.Prompt, ReplyToQuestionID: input.ReplyToQuestionID}
	err = s.repo.WithAgentConversation(userID, conversationID, func(tx *repository.Repository, q *model.AgentConversationQueue, latest *model.CloudAgentExecution) error {
		if latest.AgentDefinitionID != "" && latest.AgentDefinitionID != definition.ID {
			return kernel.Forbidden("Agent 配置与会话归属不一致")
		}
		return enqueueAgentConversationMessage(tx, userID, conversationID, input, policy, row, q, latest)
	})
	if err != nil {
		return nil, agentMessageError(err)
	}
	if row.Status == "queued" {
		if _, err = s.dispatchAgentConversation(userID, conversationID); err != nil {
			return nil, err
		}
	}
	s.wakeAgentMessages()
	return s.agentMessageReceipt(userID, conversationID, row.ID)
}

func validateAgentMessageRequest(input *AgentConversationMessageRequest) error {
	if !input.InheritRunConfiguration {
		return validateCloudAgentRequest(&input.Request)
	}
	incoming := input.Request
	input.Request = CloudAgentRequest{
		CanvasID: incoming.CanvasID, Scope: incoming.Scope, AgentDefinitionID: incoming.AgentDefinitionID,
		DramaEpisodeID: incoming.DramaEpisodeID,
		Prompt:         incoming.Prompt, IdempotencyKey: incoming.IdempotencyKey, FocusNodeIDs: incoming.FocusNodeIDs,
		PermissionMode: "request_approval", readOnlyProfile: true,
	}
	for _, validate := range []func(*CloudAgentRequest) error{validateAgentBusinessScope, validateCloudAgentRequestBasics, validateCloudAgentRequestFocus} {
		if err := validate(&input.Request); err != nil {
			return err
		}
	}
	return nil
}

// enqueueAgentConversationMessage runs inside the conversation lock: it replays
// an identical earlier message, otherwise checks the turn, question and quota
// state and inserts (and for a live run immediately delivers) the message.
func enqueueAgentConversationMessage(tx *repository.Repository, userID, conversationID string, input AgentConversationMessageRequest, policy RuntimePolicySetting, row *model.AgentQueuedMessage, q *model.AgentConversationQueue, latest *model.CloudAgentExecution) error {
	prior, lookup := tx.AgentMessageByKey(userID, row.IdempotencyKey)
	if lookup == nil {
		if prior.Fingerprint != row.Fingerprint || prior.ConversationID != conversationID {
			return repository.ErrCreationConflict
		}
		*row = *prior
		return nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return lookup
	}
	immediateInterjection, err := prepareAgentMessageDelivery(tx, userID, conversationID, &input, row, q, latest)
	if err != nil {
		return err
	}
	usage, err := tx.UserStorageUsage(userID)
	if err != nil {
		return err
	}
	incoming := len(row.RequestJSON) + len(row.Prompt) + len(row.Fingerprint)
	if immediateInterjection {
		incoming = len(row.Fingerprint)
	}
	if err = validateTaskDataGrowthQuotaWithPolicy(usage, int64(incoming), policy.Resource); err != nil {
		return err
	}
	conversationLimit, userLimit := policy.Task.AgentMaxQueuedMessagesPerConversation, policy.Task.AgentMaxQueuedMessagesPerUser
	// Immediate receipts and the single explicit answer must remain usable
	// when the ordinary task queue is full; answers are unique per question.
	if immediateInterjection || input.ReplyToQuestionID != "" {
		conversationLimit, userLimit = math.MaxInt, math.MaxInt
	}
	if err = tx.InsertAgentQueuedMessage(row, q, conversationLimit, userLimit); err != nil {
		return err
	}
	if immediateInterjection {
		if _, err = interjectCloudAgentRepository(tx, userID, latest.ID, row.ID, row.Prompt); err != nil {
			return err
		}
		if err = tx.FinishAgentQueuedMessage(row, "interjected", latest.ID); err != nil {
			return err
		}
		return tx.SaveAgentConversationQueue(q)
	}
	return nil
}

type agentMessageRunConfig struct {
	Request CloudAgentRequest `json:"request"`
	Skills  []cloudAgentSkill `json:"skills"`
}

func (frozen agentMessageRunConfig) changesEpisode(request CloudAgentRequest) bool {
	return request.DramaEpisodeID != "" && request.DramaEpisodeID != frozen.Request.DramaEpisodeID
}

func (frozen agentMessageRunConfig) newRunReason(request CloudAgentRequest, inherit bool) string {
	if frozen.changesEpisode(request) {
		return "该消息切换了分析剧集，需等待当前轮次完成后发送"
	}
	if inherit {
		return ""
	}
	for _, id := range request.SkillIDs {
		if !slices.ContainsFunc(frozen.Skills, func(skill cloudAgentSkill) bool {
			return skill.ID == id && skill.Source == skills.SkillSourceUser
		}) {
			return "该消息包含新选技能，需等待当前轮次完成后发送"
		}
	}
	return ""
}

func prepareAgentMessageDelivery(tx *repository.Repository, userID, conversationID string, input *AgentConversationMessageRequest, row *model.AgentQueuedMessage, q *model.AgentConversationQueue, latest *model.CloudAgentExecution) (bool, error) {
	if latest.ID != input.ExpectedRunID {
		return false, repository.ErrCloudAgentStaleParent
	}
	if latest.ScopeType != "" &&
		(AgentBusinessScope{Type: latest.ScopeType, ID: latest.ScopeID}) != agentBusinessScope(input.Request) {
		return false, kernel.Forbidden("不能跨业务对象追加 Agent 消息")
	}
	// The queue lock loads the checkpoint without its transcript.
	var frozen agentMessageRunConfig
	if err := json.Unmarshal([]byte(latest.StateJSON), &frozen); err != nil {
		return false, kernel.BadAuthRequest("Agent 会话业务范围无法读取")
	}
	if agentBusinessScope(frozen.Request) != agentBusinessScope(input.Request) {
		return false, kernel.Forbidden("不能跨业务对象追加 Agent 消息")
	}
	if input.ReplyToQuestionID != "" && frozen.changesEpisode(input.Request) {
		return false, &kernel.AppError{Status: 409, Code: 409, Reason: "agent_question_stale", Message: "回答问题时不能切换分析剧集"}
	}
	immediate := input.Mode == "interject" && cloudAgentAcceptsInterjection(latest.Status)
	if immediate && frozen.newRunReason(input.Request, input.InheritRunConfiguration) != "" {
		immediate = false
		if input.ReplyToQuestionID == "" {
			input.Mode, row.Mode = "queue", "queue"
		}
	}
	if err := checkAgentMessageQuestion(tx, userID, conversationID, input, q, latest.ID); err != nil {
		return false, err
	}
	if input.Mode == "interject" && cloudAgentAcceptsInterjection(latest.Status) && utf8.RuneCountInString(row.Prompt) > cloudAgentInterjectionMaxRunes {
		return false, BadAuthRequest("插话内容超过 4000 字，请改为排队")
	}
	if input.InheritRunConfiguration {
		return immediate, storeInheritedAgentMessageRequest(row, frozen.Request, input.Request)
	}
	if input.ReplyToQuestionID != "" && input.Request.DramaEpisodeID == "" && frozen.Request.DramaEpisodeID != "" {
		request := input.Request
		request.DramaEpisodeID = frozen.Request.DramaEpisodeID
		return immediate, storeAgentMessageRequest(row, request)
	}
	return immediate, nil
}

func checkAgentMessageQuestion(tx *repository.Repository, userID, conversationID string, input *AgentConversationMessageRequest, q *model.AgentConversationQueue, latestID string) error {
	if q.AwaitingQuestionID != "" && input.Mode == "interject" && (input.ReplyToQuestionID != q.AwaitingQuestionID || q.QuestionRunID != latestID) {
		return repository.ErrAgentMessageQuestionPending
	}
	if input.ReplyToQuestionID != "" && input.ReplyToQuestionID != q.AwaitingQuestionID {
		return errAgentQuestionStale
	}
	if input.ReplyToQuestionID != "" {
		pending, err := tx.AgentQuestionAnswerPending(userID, conversationID, input.ReplyToQuestionID)
		if err != nil {
			return err
		}
		if pending {
			return errAgentQuestionAnswerPending
		}
	}
	return nil
}

func storeInheritedAgentMessageRequest(row *model.AgentQueuedMessage, frozen, incoming CloudAgentRequest) error {
	frozen.Prompt = incoming.Prompt
	frozen.IdempotencyKey = incoming.IdempotencyKey
	if incoming.FocusNodeIDs != nil {
		frozen.FocusNodeIDs = incoming.FocusNodeIDs
	}
	if incoming.DramaEpisodeID != "" {
		frozen.DramaEpisodeID = incoming.DramaEpisodeID
	}
	return storeAgentMessageRequest(row, frozen)
}

func storeAgentMessageRequest(row *model.AgentQueuedMessage, request CloudAgentRequest) error {
	raw, err := json.Marshal(request)
	if err == nil {
		row.RequestJSON = string(raw)
	}
	return err
}

func (s *Service) agentMessageReceipt(userID, conversationID, id string) (*AgentMessageReceipt, error) {
	row, err := s.repo.AgentQueuedMessage(userID, conversationID, id)
	if err != nil {
		return nil, agentMessageError(err)
	}
	q, err := s.repo.AgentConversationQueue(userID, conversationID)
	if err != nil {
		return nil, agentMessageError(err)
	}
	return agentMessageReceipt(row, q), nil
}
func (s *Service) UpdateAgentQueuedMessage(userID, conversationID, id string, input AgentQueuedMessageUpdate) (*AgentMessageReceipt, error) {
	if err := s.requireAgentQueueOwner(userID, conversationID); err != nil {
		return nil, err
	}
	if input.Revision < 1 || (input.Prompt == nil) == (input.Action == "") || (input.Action != "" && input.Action != "interject") {
		return nil, BadAuthRequest("请选择编辑或插队")
	}
	if input.Prompt != nil {
		if err := validateCloudAgentPrompt(*input.Prompt, 16000); err != nil {
			return nil, err
		}
	}
	policy, err := s.RuntimePolicy()
	if err != nil {
		return nil, err
	}
	err = s.repo.WithAgentConversation(userID, conversationID, func(tx *repository.Repository, q *model.AgentConversationQueue, latest *model.CloudAgentExecution) error {
		row, err := tx.AgentQueuedMessage(userID, conversationID, id)
		if err != nil {
			return err
		}
		if row.Kind != model.AgentQueuedMessageUser {
			return gorm.ErrRecordNotFound
		}
		if row.Revision != input.Revision || row.Status != "queued" {
			return repository.ErrCreationConflict
		}
		if input.Prompt != nil {
			var request CloudAgentRequest
			if err = json.Unmarshal([]byte(row.RequestJSON), &request); err != nil {
				return err
			}
			request.Prompt = strings.TrimSpace(*input.Prompt)
			raw, err := json.Marshal(request)
			if err != nil {
				return err
			}
			usage, err := tx.UserStorageUsage(userID)
			if err != nil {
				return err
			}
			if err = validateTaskDataGrowthQuotaWithPolicy(usage, int64(len(raw)+len(request.Prompt)-len(row.RequestJSON)-len(row.Prompt)), policy.Resource); err != nil {
				return err
			}
			if err = tx.UpdateAgentQueuedMessageBody(row, string(raw), request.Prompt); err != nil {
				return err
			}
		} else {
			if q.AwaitingQuestionID != "" {
				return repository.ErrAgentMessageQuestionPending
			}
			if cloudAgentAcceptsInterjection(latest.Status) {
				var request CloudAgentRequest
				if err := json.Unmarshal([]byte(row.RequestJSON), &request); err != nil {
					return err
				}
				var frozen agentMessageRunConfig
				if err := json.Unmarshal([]byte(latest.StateJSON), &frozen); err != nil {
					return err
				}
				if reason := frozen.newRunReason(request, false); reason != "" {
					return creationConflict(reason)
				}
				if utf8.RuneCountInString(row.Prompt) > cloudAgentInterjectionMaxRunes {
					return BadAuthRequest("插话内容超过 4000 字")
				}
				if _, err = interjectCloudAgentRepository(tx, userID, latest.ID, row.ID, row.Prompt); err != nil {
					return err
				}
				if err = tx.FinishAgentQueuedMessage(row, "interjected", latest.ID); err != nil {
					return err
				}
			} else {
				if err = tx.PromoteAgentQueuedMessage(row); err != nil {
					return err
				}
			}
		}
		return tx.SaveAgentConversationQueue(q)
	})
	if err != nil {
		return nil, agentMessageError(err)
	}
	if input.Action == "interject" {
		if _, err = s.dispatchAgentConversation(userID, conversationID); err != nil {
			return nil, err
		}
	}
	s.wakeAgentMessages()
	return s.agentMessageReceipt(userID, conversationID, id)
}
func (s *Service) CancelAgentQueuedMessage(userID, conversationID, id string, revision int64) (*AgentMessageReceipt, error) {
	if err := s.requireAgentQueueOwner(userID, conversationID); err != nil {
		return nil, err
	}
	err := s.repo.WithAgentConversation(userID, conversationID, func(tx *repository.Repository, q *model.AgentConversationQueue, _ *model.CloudAgentExecution) error {
		row, err := tx.AgentQueuedMessage(userID, conversationID, id)
		if err != nil {
			return err
		}
		if row.Kind != model.AgentQueuedMessageUser {
			return gorm.ErrRecordNotFound
		}
		if row.Revision != revision || row.Status != "queued" {
			return repository.ErrCreationConflict
		}
		if err = tx.FinishAgentQueuedMessage(row, "cancelled", ""); err != nil {
			return err
		}
		// Removing the last pending message must not leave a dead "0 条 · 已暂停".
		if _, err = tx.ClearIdlePausedQueueIfEmpty(userID, conversationID, q); err != nil {
			return err
		}
		return tx.SaveAgentConversationQueue(q)
	})
	if err != nil {
		return nil, agentMessageError(err)
	}
	return s.agentMessageReceipt(userID, conversationID, id)
}
func (s *Service) UpdateAgentMessageQueue(userID, conversationID string, input AgentMessageQueueUpdate) (*AgentMessageQueueView, error) {
	if err := s.requireAgentQueueOwner(userID, conversationID); err != nil {
		return nil, err
	}
	if input.Revision < 1 || (input.Action != "pause" && input.Action != "resume") {
		return nil, BadAuthRequest("队列操作无效")
	}
	err := s.repo.WithAgentConversation(userID, conversationID, func(tx *repository.Repository, q *model.AgentConversationQueue, latest *model.CloudAgentExecution) error {
		if q.Revision != input.Revision {
			return repository.ErrCreationConflict
		}
		q.Paused = input.Action == "pause"
		q.PauseReason = ""
		if q.Paused {
			q.PauseReason = "用户暂停"
			if err := tx.InvalidateAgentMessageClaims(userID, conversationID); err != nil {
				return err
			}
		}
		// Resuming after a failed/cancelled turn must not keep an unanswerable
		// explicit-answer gate; a completed question keeps waiting on purpose.
		if input.Action == "resume" && q.AwaitingQuestionID != "" && (latest.Status != "completed" || q.QuestionRunID != latest.ID) {
			q.AwaitingQuestionID = ""
			q.QuestionRunID = ""
		}
		return tx.SaveAgentConversationQueue(q)
	})
	if err != nil {
		return nil, agentMessageError(err)
	}
	s.wakeAgentMessages()
	return s.AgentMessageQueue(userID, conversationID)
}
func (s *Service) AgentUISettings(userID string) (*model.AgentUISetting, error) {
	if userID == "" {
		return nil, kernel.Unauthorized("请先登录")
	}
	return s.repo.AgentUISettings(userID)
}
func (s *Service) UpdateAgentUISettings(userID string, input model.AgentUISetting) (*model.AgentUISetting, error) {
	if userID == "" {
		return nil, kernel.Unauthorized("请先登录")
	}
	if input.Revision < 0 || (input.DefaultSendMode != "interject" && input.DefaultSendMode != "queue") {
		return nil, BadAuthRequest("默认发送方式无效")
	}
	input.UserID = userID
	err := s.repo.SaveAgentUISettings(&input)
	return &input, agentMessageError(err)
}
