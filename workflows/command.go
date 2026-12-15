package workflows

import (
	"context"
	"fmt"
	"whatsabladerunner/pkg/bot"
	"whatsabladerunner/pkg/llm"
	"whatsabladerunner/pkg/tasks"
	"whatsabladerunner/pkg/workflow"
)

// BotProcessStep calls the bot to process the message.
type BotProcessStep struct {
	Bot            *bot.Bot
	Mode           string
	ContextMsgs    []string
	SendFunc       func(string)
	SendMasterFunc func(string)
}

func (s *BotProcessStep) Name() string {
	return "Bot Process"
}

func (s *BotProcessStep) Execute(ctx context.Context, input interface{}) (interface{}, error) {
	msg, ok := input.(string)
	if !ok {
		return nil, fmt.Errorf("expected string input")
	}

	response, err := s.Bot.ProcessCommand(ctx, s.Mode, msg, s.ContextMsgs, s.SendFunc, s.SendMasterFunc)
	if err != nil {
		return nil, fmt.Errorf("bot process failed: %w", err)
	}

	return response, nil
}

type CommandWorkflow struct {
	Bot            *bot.Bot
	SendFunc       func(string)
	SendMasterFunc func(string)
}

// NewCommandWorkflowWithBot reuses an existing Bot instance for command execution.
func NewCommandWorkflowWithBot(b *bot.Bot, sendFunc func(string), sendMasterFunc func(string)) *CommandWorkflow {
	return &CommandWorkflow{
		Bot:            b,
		SendFunc:       sendFunc,
		SendMasterFunc: sendMasterFunc,
	}
}

// NewCommandWorkflow creates a standalone CommandWorkflow with a dedicated Bot instance.
func NewCommandWorkflow(client llm.Client, sendFunc func(string), sendMasterFunc func(string), contacts string, startTaskCallback func(*tasks.Task), reporter tasks.Reporter, searchFunc func(string) string) *CommandWorkflow {
	b := bot.NewBot(client, "config", sendFunc, sendMasterFunc, contacts, reporter)
	b.StartTaskCallback = startTaskCallback
	b.RegisterSearchContacts(searchFunc)
	return NewCommandWorkflowWithBot(b, sendFunc, sendMasterFunc)
}

func (c *CommandWorkflow) Run(ctx context.Context, input string, contextMsgs []string) {
	processStep := &BotProcessStep{
		Bot:            c.Bot,
		Mode:           bot.ModeCommand,
		ContextMsgs:    contextMsgs,
		SendFunc:       c.SendFunc,
		SendMasterFunc: c.SendMasterFunc,
	}

	wf := workflow.NewWorkflow("Command Workflow", processStep)

	_, err := wf.Execute(ctx, input)
	if err != nil {
		fmt.Printf("Command Workflow failed: %v\n", err)
	}
}
