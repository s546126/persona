package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/screen"
)

var (
	errCodexAnswerQueued          = errors.New("the answer is queued")
	errCodexAnswerUnconfirmed     = i18n.Err("assistant-codex_delivery.unconfirmed")
	errInvalidCodexQuestionAnswer = i18n.Err("assistant-codex_delivery.invalid_answer")
)

const codexAnswerRetry = time.Second

func (p *pending) displayInteraction() proto.Interaction {
	ix := p.ix
	ix.AnswerState = p.answerDelivery
	ix.AnswerWaitReason = p.answerWaitReason
	ix.CanInterruptAnswer = ix.CanInterruptAnswer && p.answerDelivery.IsQueued() && !p.answerInterruptRequested
	return ix
}

func validateCodexQuestionAnswer(ix proto.Interaction, r proto.Resolution) error {
	if len(ix.Questions) == 0 || len(r.Answers) != len(ix.Questions) {
		return errInvalidCodexQuestionAnswer
	}
	for _, q := range ix.Questions {
		if strings.TrimSpace(r.Answers[q.Question]) == "" {
			return errInvalidCodexQuestionAnswer
		}
	}
	return nil
}

// deliverCodexAnswer owns this occurrence's answer. Only the node's explicit
// preflight refusal permits another attempt. An ambiguous send is never replayed.
func (s *Service) deliverCodexAnswer(ctx context.Context, p *pending, r proto.Resolution, by string) {
	ix := p.ix
	ctx, cancel := context.WithDeadline(ctx, ix.ExpiresAt)
	defer cancel()
	s.showCodexAnswer(p)
	params := map[string]any{
		"session_id": ix.SessionID, "id": ix.ID, "created_at": ix.CreatedAt,
		"resolution": r, "wait_until_idle": true,
	}
	if ix.CanAnswerWorking || ix.CanInterruptAnswer {
		params["allow_native_question"] = true
	}
	for {
		s.fleet.mu.Lock()
		current := s.fleet.interactions[ix.ID] == p
		s.fleet.mu.Unlock()
		if !current {
			return
		}
		if ctx.Err() != nil {
			s.finishCodexAnswer(p, r, by, proto.CodexAnswerGone)
			return
		}
		attempt, stop := context.WithTimeout(ctx, codexAnswerTimeout)
		err := s.nodeCall(attempt, ix.MachineID, "codex.answer", params, nil)
		stop()
		var re *rpc.Error
		if err == nil {
			s.finishCodexAnswer(p, r, by, "")
			return
		}
		code := proto.AnswerUnconfirmed
		if errors.As(err, &re) {
			code = re.Code
		}
		switch code {
		case proto.CodexAnswerBusy:
			reason := "busy"
			if !ix.CanAnswerWorking {
				reason = "older_peer"
			}
			if re != nil {
				var detail struct {
					Reason string `json:"reason"`
				}
				_ = json.Unmarshal(re.Data, &detail)
				if detail.Reason != "" {
					reason = detail.Reason
				}
			}
			s.fleet.mu.Lock()
			changed := p.answerWaitReason != reason
			p.answerWaitReason = reason
			s.fleet.mu.Unlock()
			if changed {
				s.logf("Codex answer waiting session=%s card=%s reason=%s", ix.SessionID, ix.ID, reason)
				s.showCodexAnswer(p)
			}
			select {
			case <-ctx.Done():
			case <-time.After(codexAnswerRetry):
			case <-p.answerInterrupt:
				r.Action = "interrupt_and_deliver"
				params["resolution"] = r
				s.showCodexAnswer(p)
			}
		case proto.CodexAnswerGone, screen.PromptChanged:
			s.finishCodexAnswer(p, r, by, proto.CodexAnswerGone)
			return
		default:
			if code != screen.InputDraft && code != screen.DialogOpen {
				code = proto.AnswerUnconfirmed
			}
			s.fleet.mu.Lock()
			if s.fleet.interactions[ix.ID] == p {
				p.answerDelivery = p.answerDelivery.AfterAttempt(code)
			}
			s.fleet.mu.Unlock()
			s.showCodexAnswer(p)
			return
		}
	}
}

func (s *Service) showCodexAnswer(p *pending) {
	s.fleet.mu.Lock()
	ix := p.displayInteraction()
	current := s.fleet.interactions[ix.ID] == p
	s.fleet.mu.Unlock()
	if current {
		s.show(ix)
	}
}

func (s *Service) finishCodexAnswer(p *pending, r proto.Resolution, by, failure string) {
	ix := p.ix
	s.fleet.mu.Lock()
	if s.fleet.interactions[ix.ID] != p {
		s.fleet.mu.Unlock()
		return
	}
	delete(s.fleet.interactions, ix.ID)
	p.answerDelivery = p.answerDelivery.AfterAttempt(failure)
	status := "failed"
	var kept *proto.Resolution
	if failure == "" {
		status = endStatus(r)
		if s.fleet.codexAnswered == nil {
			s.fleet.codexAnswered = make(map[string]time.Time)
		}
		if s.fleet.codexEnded == nil {
			s.fleet.codexEnded = make(map[string]time.Time)
		}
		s.fleet.codexAnswered[ix.ID] = ix.CreatedAt
		s.fleet.codexEnded[ix.ID] = time.Now()
		told := redacted(ix, r)
		kept = &told
		p.answeredBy, p.answeredReason, p.answeredWith = r.AnsweredBy, r.Reason, r.Answers
	}
	s.fleet.mu.Unlock()
	if err := s.recordEndOccurrenceStrictBy(ix, status, by, kept); err != nil {
		s.logf("record Codex answer delivery: %v", err)
	}
	if kept != nil {
		s.channelsEnded(ix, kept)
	}
	s.finished(p)
	if kept != nil {
		s.interactionResolvedSoon(context.Background(), InteractionResolved{Interaction: ix, Resolution: *kept, Status: status})
	}
}
