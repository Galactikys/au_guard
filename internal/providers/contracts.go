package providers

import "context"

type Request struct{ Prompt string }
type Response struct{ Text string }
type Model interface {
	Complete(context.Context, Request) (Response, error)
}
type ReplayModel struct{ Answer Response }

func (m ReplayModel) Complete(ctx context.Context, _ Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	return m.Answer, nil
}

var _ Model = ReplayModel{}
