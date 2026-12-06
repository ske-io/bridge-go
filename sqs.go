package bridge

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// sqsSender sends job messages with the AWS SDK. The client is made on the
// first send, so a process that never dispatches never loads the AWS
// configuration; a failure to make it is retried on the next send.
type sqsSender struct {
	mu     sync.Mutex
	client *sqs.Client
}

func (s *sqsSender) SendMessage(ctx context.Context, queueURL, body string, delay time.Duration) error {
	client, err := s.get(ctx)
	if err != nil {
		return err
	}
	in := &sqs.SendMessageInput{QueueUrl: aws.String(queueURL), MessageBody: aws.String(body)}
	if delay > 0 {
		in.DelaySeconds = int32(delay / time.Second)
	}
	_, err = client.SendMessage(ctx, in)
	return err
}

func (s *sqsSender) get(ctx context.Context) (*sqs.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	var opts []func(*config.LoadOptions) error
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = os.Getenv("AWS_DEFAULT_REGION")
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	s.client = sqs.NewFromConfig(cfg)
	return s.client, nil
}
