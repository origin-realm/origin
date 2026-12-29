package main

import (
	"context"
	"fmt"

	"github.com/origin-realm/origin/cmd/oh/house"
	"github.com/origin-realm/origin/worldpack/oh"
)

type taskPageCard struct {
	ID      string    `json:"id"`
	Preview string    `json:"preview"`
	Status  oh.Status `json:"status"`
}

type taskPage struct {
	Tasks []taskPageCard `json:"tasks"`
	Next  string         `json:"after,omitempty"`
}

func (cmd command) tasks(ctx context.Context, after, id string) error {
	s, _, err := cmd.stage(ctx, false)
	if err != nil {
		return err
	}
	if why := s.HistoricalRefusal(); why != "" {
		return fmt.Errorf("Cannot list tasks: %s", why)
	}
	if id != "" {
		row, err := lookup(s, id)
		if err != nil {
			return err
		}
		return cmd.write(row)
	}
	return cmd.write(buildTaskPage(s.Rows(), after))
}

func buildTaskPage(rows []oh.Row, after string) taskPage {
	const pageSize = 10
	page := taskPage{Tasks: make([]taskPageCard, 0, pageSize)}
	for _, row := range rows {
		if row.Task <= after {
			continue
		}
		if len(page.Tasks) == pageSize {
			page.Next = page.Tasks[pageSize-1].ID
			break
		}
		page.Tasks = append(page.Tasks, taskPageCard{row.Task, house.TaskPreview(row.Question.Words), row.Status})
	}
	return page
}
