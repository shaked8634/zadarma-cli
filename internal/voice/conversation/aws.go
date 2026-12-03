package conversation

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	brtypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/aws-sdk-go-v2/service/polly"
	"github.com/aws/aws-sdk-go-v2/service/polly/types"
	"github.com/aws/aws-sdk-go-v2/service/transcribestreaming"
	trtypes "github.com/aws/aws-sdk-go-v2/service/transcribestreaming/types"
	"github.com/zadarma/zadarma-cli/internal/voice"
)

type TranscribeAPI interface {
	StartStreamTranscription(context.Context, *transcribestreaming.StartStreamTranscriptionInput, ...func(*transcribestreaming.Options)) (*transcribestreaming.StartStreamTranscriptionOutput, error)
}
type BedrockAPI interface {
	Converse(context.Context, *bedrockruntime.ConverseInput, ...func(*bedrockruntime.Options)) (*bedrockruntime.ConverseOutput, error)
}
type PollyAPI interface {
	SynthesizeSpeech(context.Context, *polly.SynthesizeSpeechInput, ...func(*polly.Options)) (*polly.SynthesizeSpeechOutput, error)
}

// AWSConfig requires explicit deployment choices and injected SDK clients. It
// never loads credentials or contacts a service itself.
type AWSConfig struct {
	Region, Language, ModelID, VoiceID string
	Greeting                           string
	Transcribe                         TranscribeAPI
	Bedrock                            BedrockAPI
	Polly                              PollyAPI
}

func NewAWS(cfg AWSConfig) (*Engine, error) {
	if strings.TrimSpace(cfg.Region) == "" || strings.TrimSpace(cfg.Language) == "" || strings.TrimSpace(cfg.ModelID) == "" || strings.TrimSpace(cfg.VoiceID) == "" {
		return nil, errors.New("AWS region, transcription language, Bedrock model, and Polly voice must be explicit")
	}
	if cfg.Transcribe == nil || cfg.Bedrock == nil || cfg.Polly == nil {
		return nil, errors.New("AWS clients are required")
	}
	return New(Config{Transcriber: AWSTranscriber{Client: cfg.Transcribe, Language: cfg.Language}, Responder: BedrockResponder{Client: cfg.Bedrock, ModelID: cfg.ModelID}, Synthesizer: PollySynthesizer{Client: cfg.Polly, VoiceID: cfg.VoiceID}, Greeting: cfg.Greeting, MaxFrames: 250, SilenceFrames: 10, IdleTimeout: 10 * time.Second, MaxDuration: 3 * time.Minute})
}

// LoadAWSClients is only used by an explicitly selected live provider mode.
func LoadAWSClients(ctx context.Context, region string) (TranscribeAPI, BedrockAPI, PollyAPI, error) {
	if strings.TrimSpace(region) == "" {
		return nil, nil, nil, errors.New("AWS region is required")
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("load AWS configuration: %w", err)
	}
	return transcribestreaming.NewFromConfig(cfg), bedrockruntime.NewFromConfig(cfg), polly.NewFromConfig(cfg), nil
}

type AWSTranscriber struct {
	Client   TranscribeAPI
	Language string
}

func (t AWSTranscriber) Transcribe(ctx context.Context, frames []voice.Frame, emit func(TranscriptEvent)) (string, error) {
	if t.Client == nil {
		return "", errors.New("Transcribe client is required")
	}
	if len(frames) == 0 {
		return "", nil
	}
	if len(frames) > 250 {
		return "", errors.New("utterance exceeds 5 second frame bound")
	}
	out, err := t.Client.StartStreamTranscription(ctx, &transcribestreaming.StartStreamTranscriptionInput{LanguageCode: trtypes.LanguageCode(t.Language), MediaEncoding: trtypes.MediaEncodingPcm, MediaSampleRateHertz: aws.Int32(voice.SampleRate)})
	if err != nil {
		return "", err
	}
	stream := out.GetStream()
	defer func() { _ = stream.Close() }()
	readerDone := make(chan struct{})
	var finals []string
	go func() {
		defer close(readerDone)
		for event := range stream.Events() {
			ev, ok := event.(*trtypes.TranscriptResultStreamMemberTranscriptEvent)
			if !ok || ev.Value.Transcript == nil {
				continue
			}
			for _, result := range ev.Value.Transcript.Results {
				for _, alt := range result.Alternatives {
					if alt.Transcript != nil {
						item := TranscriptEvent{Text: *alt.Transcript, Final: !result.IsPartial}
						if emit != nil {
							emit(item)
						}
						if item.Final {
							finals = append(finals, item.Text)
						}
						break
					}
				}
			}
		}
	}()
	for start := 0; start < len(frames); start += 50 {
		end := start + 50
		if end > len(frames) {
			end = len(frames)
		}
		buf := make([]byte, (end-start)*voice.FrameSamples*2)
		off := 0
		for _, f := range frames[start:end] {
			for _, sample := range f {
				binary.LittleEndian.PutUint16(buf[off:], uint16(sample))
				off += 2
			}
		}
		if err := stream.Send(ctx, &trtypes.AudioStreamMemberAudioEvent{Value: trtypes.AudioEvent{AudioChunk: buf}}); err != nil {
			return "", err
		}
	}
	if err := stream.Close(); err != nil {
		return "", err
	}
	<-readerDone
	return strings.TrimSpace(strings.Join(finals, " ")), stream.Err()
}

type BedrockResponder struct {
	Client  BedrockAPI
	ModelID string
}

func (r BedrockResponder) Respond(ctx context.Context, text string) (Action, error) {
	return r.RespondWithHistory(ctx, nil, text)
}

func (r BedrockResponder) RespondWithHistory(ctx context.Context, history []Turn, text string) (Action, error) {
	if r.Client == nil || strings.TrimSpace(r.ModelID) == "" {
		return Action{}, errors.New("bedrock client and model are required")
	}
	system := "You are a concise phone conversation assistant. Reply with speech only. Do not claim to change account settings, initiate calls, or take actions outside this conversation. If the caller says goodbye, reply with exactly GOODBYE."
	messages := make([]brtypes.Message, 0, len(history)+1)
	for _, turn := range history {
		role := brtypes.ConversationRoleUser
		if turn.Role == "assistant" {
			role = brtypes.ConversationRoleAssistant
		}
		messages = append(messages, brtypes.Message{Role: role, Content: []brtypes.ContentBlock{&brtypes.ContentBlockMemberText{Value: turn.Text}}})
	}
	messages = append(messages, brtypes.Message{Role: brtypes.ConversationRoleUser, Content: []brtypes.ContentBlock{&brtypes.ContentBlockMemberText{Value: text}}})
	out, err := r.Client.Converse(ctx, &bedrockruntime.ConverseInput{ModelId: aws.String(r.ModelID), System: []brtypes.SystemContentBlock{&brtypes.SystemContentBlockMemberText{Value: system}}, Messages: messages})
	if err != nil {
		return Action{}, err
	}
	msg, ok := out.Output.(*brtypes.ConverseOutputMemberMessage)
	if !ok {
		return Action{}, errors.New("bedrock returned no message")
	}
	var speech strings.Builder
	for _, block := range msg.Value.Content {
		if t, ok := block.(*brtypes.ContentBlockMemberText); ok {
			speech.WriteString(t.Value)
		}
	}
	answer := strings.TrimSpace(speech.String())
	if answer == "" {
		return Action{}, errors.New("bedrock returned empty speech")
	}
	if strings.EqualFold(answer, "GOODBYE") {
		return Action{Hangup: true}, nil
	}
	return Action{Text: answer}, nil
}

type PollySynthesizer struct {
	Client  PollyAPI
	VoiceID string
}

func (s PollySynthesizer) Synthesize(ctx context.Context, text string) ([]voice.Frame, error) {
	if s.Client == nil || strings.TrimSpace(s.VoiceID) == "" {
		return nil, errors.New("Polly client and voice are required")
	}
	out, err := s.Client.SynthesizeSpeech(ctx, &polly.SynthesizeSpeechInput{Text: aws.String(text), VoiceId: types.VoiceId(s.VoiceID), OutputFormat: types.OutputFormatPcm, SampleRate: aws.String("16000")})
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.AudioStream.Close() }()
	audio, err := io.ReadAll(io.LimitReader(out.AudioStream, voice.SampleRate*2*10+1))
	if err != nil {
		return nil, err
	}
	if len(audio) > voice.SampleRate*2*10 {
		return nil, errors.New("Polly output exceeds 10 second bound")
	}
	if len(audio)%2 != 0 {
		return nil, errors.New("Polly returned malformed PCM")
	}
	count := (len(audio) + voice.FrameSamples*2 - 1) / (voice.FrameSamples * 2)
	frames := make([]voice.Frame, count)
	for i := 0; i < len(audio); i += 2 {
		frame := (i / 2) / voice.FrameSamples
		sample := (i / 2) % voice.FrameSamples
		frames[frame][sample] = int16(binary.LittleEndian.Uint16(audio[i : i+2]))
	}
	return frames, nil
}
