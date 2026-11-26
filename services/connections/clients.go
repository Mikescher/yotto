package connections

import (
	"context"

	"yotto/models"
	"yotto/services/llm"
	"yotto/services/scnapi"
	"yotto/services/webdav"
	"yotto/services/youtube"
)

// WebDAV builds a client for connection id; o.HTTPClient defaults to the service's.
func (s *Service) WebDAV(ctx context.Context, id models.ConnectionID, o webdav.Options) (*webdav.Client, error) {
	cfg, _, err := Load[WebDAVConfig](ctx, s, id, models.ConnectionTypeWebDAV)
	if err != nil {
		return nil, err
	}
	return s.webdavClient(cfg, o)
}

func (s *Service) webdavClient(cfg WebDAVConfig, o webdav.Options) (*webdav.Client, error) {
	if o.HTTPClient == nil {
		o.HTTPClient = s.conf.HTTPClient
	}
	return webdav.New(webdav.Config{URL: cfg.URL, User: cfg.User, Password: cfg.Password}, o)
}

// SCNClient builds the sender for connection id.
func (s *Service) SCNClient(ctx context.Context, id models.ConnectionID) (*scnapi.Client, SCNConfig, error) {
	cfg, err := s.SCN(ctx, id)
	if err != nil {
		return nil, cfg, err
	}
	c, err := scnapi.New(cfg.Key, cfg.ServerURL, s.conf.HTTPClient)
	return c, cfg, err
}

func (s *Service) YouTube(ctx context.Context, id models.ConnectionID) (*youtube.Client, error) {
	cfg, _, err := Load[YouTubeConfig](ctx, s, id, models.ConnectionTypeYouTube)
	if err != nil {
		return nil, err
	}
	return s.youtubeClient(cfg)
}

func (s *Service) youtubeClient(cfg YouTubeConfig) (*youtube.Client, error) {
	return youtube.New(youtube.Config{APIKey: cfg.APIKey, BaseURL: cfg.BaseURL}, youtube.Options{HTTPClient: s.conf.HTTPClient})
}

func (s *Service) LLM(ctx context.Context, id models.ConnectionID) (*llm.Client, error) {
	cfg, _, err := Load[LLMConfig](ctx, s, id, models.ConnectionTypeLLM)
	if err != nil {
		return nil, err
	}
	return s.llmClient(cfg)
}

func (s *Service) llmClient(cfg LLMConfig) (*llm.Client, error) {
	return llm.New(llm.Config{APIKey: cfg.APIKey, Model: cfg.Model, BaseURL: cfg.BaseURL}, llm.Options{HTTPClient: s.conf.HTTPClient})
}
