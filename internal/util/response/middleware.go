package response

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"

	"github.com/FuturFusion/operations-center/internal/util/logger"
)

// StatusClientClosedRequest is the non-standard status code 499 for a request
// the client canceled before the response. The code is not a server error.
const StatusClientClosedRequest = 499

func With(handler HandlerFunc, middlewares ...func(next HandlerFunc) HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log := slog.With(slog.String("method", r.Method), slog.Any("request_uri", logger.RedactedURL(r.URL.RequestURI())), slog.String("ip", r.RemoteAddr))

		next := handler
		for _, middleware := range slices.Backward(middlewares) {
			next = middleware(next)
		}

		resp := clientClosedResponse(r.Context(), next(r))

		logResponse(r.Context(), log, resp)

		Render(r.Context(), log, w, resp)
	}
}

// Render writes resp to w. It aborts the connection, if rendering fails after the response is started.
func Render(ctx context.Context, log *slog.Logger, w http.ResponseWriter, resp Response) {
	tw := &trackingWriter{ResponseWriter: w}

	err := resp.Render(tw)
	if err == nil {
		return
	}

	// An error can not be reported anymore, once the response is started.
	if tw.started {
		log.ErrorContext(ctx, "Failed rendering started HTTP response, aborting connection", logger.Err(err))
		panic(http.ErrAbortHandler)
	}

	writeErr := clientClosedResponse(ctx, SmartError(err)).Render(w)
	if writeErr != nil {
		log.ErrorContext(ctx, "Failed writing error for HTTP response", logger.Err(err), slog.Any("write_err", writeErr))
		return
	}

	log.ErrorContext(ctx, "Render error")
}

// clientClosedResponse replaces a server error with the status code 499 if the
// canceled request caused it. It checks the context and the error. The server
// can cancel an internal operation. A canceled request can also fail for
// another reason. Both remain server errors.
func clientClosedResponse(ctx context.Context, resp Response) Response {
	errResp, ok := resp.(*errorResponse)
	if !ok || errResp.code < http.StatusInternalServerError {
		return resp
	}

	if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(errResp.err, context.Canceled) {
		return resp
	}

	return &errorResponse{
		code:   StatusClientClosedRequest,
		msg:    "Client closed request",
		reason: errResp.reason,
		err:    errResp.err,
	}
}

// trackingWriter records, if the response has been started.
type trackingWriter struct {
	http.ResponseWriter

	started bool
}

func (w *trackingWriter) WriteHeader(statusCode int) {
	w.started = true
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *trackingWriter) Write(p []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(p)
}

// Hijack implements [http.Hijacker], an error can not be reported on a hijacked connection.
func (w *trackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}

	w.started = true

	return conn, rw, nil
}

// Unwrap gives http.ResponseController access to the wrapped writer.
func (w *trackingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// logResponse reports the outcome of the request. It is the single place, where
// a failed request is logged, the layers below report their errors to the
// caller instead of logging them.
func logResponse(ctx context.Context, log *slog.Logger, resp Response) {
	statusCode := resp.Code()

	switch {
	case statusCode == -1:
		log.DebugContext(ctx, "Manual response, response code unknown")

	case statusCode >= 400 && statusCode < 600:
		attrs := []slog.Attr{
			slog.Int("status_code", statusCode),
			slog.String("response", logger.RedactedString("response", resp.String())),
		}

		errResp, ok := resp.(*errorResponse)
		if ok {
			attrs = append(attrs, slog.String("reason", string(errResp.reason)))

			if len(errResp.details) > 0 {
				attrs = append(attrs, slog.Any("details", logger.Redacted(errResp.details)))
			}

			if errResp.err != nil {
				attrs = append(attrs, logger.Err(errResp.err))
			}
		}

		level := slog.LevelWarn
		if statusCode >= 500 {
			level = slog.LevelError
		}

		log.LogAttrs(ctx, level, "Request failed", attrs...)

	default:
		// Response content is omitted, since it might be huge.
		log.DebugContext(ctx, "Response", slog.Int("status_code", statusCode))
	}
}
