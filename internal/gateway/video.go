package gateway

import "github.com/Sharikfi/tg2sip-go/internal/video"

func (g *Gateway) startVideo(c *call) {
	if !g.cfg.Video.Enabled() {
		return
	}
	c.workers.Add(1)
	go func() {
		defer c.workers.Done()
		if err := video.Run(c.ctx, g.cfg.Video, c.media.PushVideo); err != nil && c.ctx.Err() == nil {
			g.log.Warn("video source stopped; audio continues", "call", c.id)
		}
	}()
}
