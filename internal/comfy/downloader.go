package comfy

import (
	"context"
	"errors"
	"net/http"

	"github.com/master-bogdan/local-ai-lab/internal/download"
)

type Progress = download.Progress

type Downloader struct {
	downloader *download.Downloader
}

func NewDownloader(client *http.Client) *Downloader {
	return &Downloader{downloader: download.New(client)}
}

func (d *Downloader) Install(ctx context.Context, pack Pack, root string, progress Progress) error {
	if d == nil || d.downloader == nil {
		return errors.New("HTTP client is required")
	}
	assets := make([]download.Asset, len(pack.Assets))
	for index, asset := range pack.Assets {
		assets[index] = download.Asset(asset)
	}
	return d.downloader.Install(ctx, assets, root, progress)
}
