package minyan

import (
	"errors"

	"github.com/zendev-sh/goai"
)

// ErrBusy is returned by Prompt and Continue while a run is active.
var ErrBusy = errors.New("agent is already processing a prompt; use Steer() or FollowUp() to queue messages, or wait for completion")

// ErrMaxTurns is returned by Prompt and Continue when LoopConfig.MaxTurns ended the run before the
// model was done. Every tool call in the transcript has its result, so Continue lets the model carry on
// with a new count. When it was a FinishTurn hook that wanted to go on after a finished reply, there
// is nothing to continue from: send a new Prompt.
var ErrMaxTurns = errors.New("the run reached its maximum number of turns")

// RunError is returned by Prompt and Continue when the run ended because a model call failed or was
// aborted. The failed turn is in the transcript, and the next Prompt carries on from there.
//
// It wraps the error of the model call, so errors.As finds an *APIError or *ContextOverflowError in
// it and errors.Is an ErrContentFilter.
type RunError struct {
	Reason  StopReason // StopError or StopAborted
	Message string     // the ErrorMessage of the failed turn
	cause   error
}

func (e *RunError) Error() string {
	if e.Message == "" {
		return "the model call failed"
	}
	return e.Message
}

// Unwrap returns the error of the model call, or nil if the stream function gave only a text. For an
// aborted run it is context.DeadlineExceeded when the ctx passed to Prompt timed out, else
// context.Canceled.
func (e *RunError) Unwrap() error { return e.cause }

// APIError is a vendor's refusal of a request. StatusCode tells a bad key (401) from a rate limit
// (429); it is 0 when the vendor reported the error in the middle of a reply. ResponseBody can repeat
// parts of the request, so don't show it to users.
type APIError = goai.APIError

// ContextOverflowError means that the conversation is too long for the model. See Compaction.
type ContextOverflowError = goai.ContextOverflowError

// ErrContentFilter means that the vendor's content filter blocked the reply or cut it off. The
// blocked question stays in the transcript, so asking again is likely to be blocked too.
var ErrContentFilter = errors.New("the vendor's content filter blocked the reply")

// ErrIncompleteReply means that the reply stopped halfway: the connection to the vendor closed before
// the vendor said that the reply was done. What had arrived is in the transcript.
var ErrIncompleteReply = errors.New("the reply is incomplete: the connection closed before the model was done")

// errVendorFailed is for a vendor that gives up on a reply without saying more, as Gemini does when
// the model writes a malformed tool call.
var errVendorFailed = errors.New("the vendor ended the reply with an error")

// ErrNothingToContinue is returned by Continue when no message is waiting for a reply: the transcript
// is empty or ends with a finished reply.
var ErrNothingToContinue = errors.New("nothing to continue: no message is waiting for a reply")
