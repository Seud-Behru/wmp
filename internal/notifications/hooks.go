package notifications

import (
	"context"
	"fmt"
)

// EventBridge adapts *notifications.Service to the lightweight notification hook interfaces
// exposed by tasks, collaboration, penalties, and worklogs without introducing circular imports.
type EventBridge struct {
	svc *Service
}

func NewEventBridge(svc *Service) *EventBridge {
	return &EventBridge{svc: svc}
}

func (b *EventBridge) NotifyTaskAssigned(ctx context.Context, orgID, recipientID, taskID, taskKey, taskTitle string) error {
	return b.svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: recipientID,
		EventType:       EventTaskAssigned,
		Channels:        []string{ChannelInApp, ChannelEmail, ChannelTelegram},
		Title:           fmt.Sprintf("Assigned to %s", taskKey),
		Body:            fmt.Sprintf("You were assigned to task %s (%s).", taskKey, taskTitle),
		EntityType:      "task",
		EntityID:        taskID,
	})
}

func (b *EventBridge) NotifyMentionEmail(ctx context.Context, orgID, recipientID, taskID string) error {
	// In-app COMMENT_MENTION row is inserted inside collaboration.CreateComment transaction.
	return b.svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: recipientID,
		EventType:       EventCommentMention,
		Channels:        []string{ChannelEmail, ChannelTelegram},
		Title:           "Mentioned in task comment",
		Body:            fmt.Sprintf("You were mentioned in a comment on task %s.", taskID),
		EntityType:      "task",
		EntityID:        taskID,
	})
}

func (b *EventBridge) NotifyDueSoon(ctx context.Context, orgID, userID, taskID, taskKey, taskTitle, dueDate string) error {
	// Keep messages free of confidential score totals (BR-07, penalty Rule 10).
	return b.svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: userID,
		EventType:       EventTaskDueSoon,
		Channels:        []string{ChannelInApp, ChannelEmail, ChannelTelegram},
		Title:           "Task due soon reminder",
		Body:            fmt.Sprintf("Task %s (%s) is due on %s. Please complete it before the deadline.", taskKey, taskTitle, dueDate),
		EntityType:      "task",
		EntityID:        taskID,
		DedupeKey:       "DUE_SOON:" + taskID + ":" + dueDate,
	})
}

func (b *EventBridge) NotifyOverdue(ctx context.Context, orgID, userID, taskID, taskKey, taskTitle, dueDate string) error {
	// Keep messages free of confidential penalty totals (BR-07).
	return b.svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: userID,
		EventType:       EventTaskOverdue,
		Channels:        []string{ChannelInApp, ChannelEmail, ChannelTelegram},
		Title:           fmt.Sprintf("Overdue task: %s", taskKey),
		Body:            fmt.Sprintf("Task %s (%s) passed its due date (%s).", taskKey, taskTitle, dueDate),
		EntityType:      "task",
		EntityID:        taskID,
		DedupeKey:       "OVERDUE:" + taskID + ":" + dueDate,
	})
}

func (b *EventBridge) NotifyPenaltyProposed(ctx context.Context, orgID, evaluatorID, projectID string, count int) error {
	// Never include individual score amounts or totals in outbox/email notices (BR-07, FR-EVL-12).
	return b.svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: evaluatorID,
		EventType:       EventPenaltyProposed,
		Channels:        []string{ChannelInApp, ChannelEmail, ChannelTelegram},
		Title:           "Pending late penalties for review",
		Body:            fmt.Sprintf("%d new late-submission penalty proposal(s) await evaluation review.", count),
		EntityType:      "project",
		EntityID:        projectID,
	})
}

func (b *EventBridge) NotifyBlockedWorkLog(ctx context.Context, orgID, taskID, actorID string) error {
	// In-app WORK_LOG_BLOCKED notification to team leads is recorded by worklogs.AlertTeamLeadOnBlocked.
	return nil
}

func (b *EventBridge) NotifyWorkLogReviewed(ctx context.Context, orgID, recipientID, workLogID, decision, note string) error {
	title := "Work log approved"
	body := "Your work log was approved."
	if decision == "REJECTED" {
		title = "Work log rejected"
		body = fmt.Sprintf("Your work log was rejected: %s", note)
	} else if note != "" {
		body = fmt.Sprintf("Your work log was approved: %s", note)
	}
	return b.svc.Notify(ctx, orgID, DispatchInput{
		RecipientUserID: recipientID,
		EventType:       EventWorkLogReviewed,
		Channels:        []string{ChannelInApp, ChannelEmail, ChannelTelegram},
		Title:           title,
		Body:            body,
		EntityType:      "work_log",
		EntityID:        workLogID,
	})
}
