package app

import "rpgmaker-online/internal/gamemeta"

type gameDetailCacheKey struct {
	gameID     int64
	updatedAt  int64
	globalGen  uint64
	perGameGen uint64
}

// gameDetailStatic holds the game-scoped portions of the detail response that
// change rarely and are shared by every viewer. Per-user state (favorites,
// saves, snapshots, own review) stays outside the cache.
type gameDetailStatic struct {
	Gallery     []GameGalleryImage
	RatingAvg   float64
	RatingCount int
	Reviews     []GameReview
	Tags        []LocalizedTag
	SourcePage  *gamemeta.Page
	CustomCover bool
}

func (a *App) gameDetailStaticFor(g Game) gameDetailStatic {
	globalGen, perGameGen := a.store.gameDetailCacheParts(g.ID)
	key := gameDetailCacheKey{gameID: g.ID, updatedAt: g.UpdatedAt, globalGen: globalGen, perGameGen: perGameGen}
	if a.gameDetailCache != nil {
		if cached, ok := a.gameDetailCache.Get(key); ok {
			return cached
		}
	}
	data := gameDetailStatic{Gallery: []GameGalleryImage{}, Reviews: []GameReview{}, Tags: []LocalizedTag{}}
	if gallery, err := a.store.ListGameImages(g.ID); err == nil && gallery != nil {
		data.Gallery = gallery
	}
	if stats, err := a.store.GetGameRatingStats(g.ID); err == nil {
		data.RatingAvg, data.RatingCount = stats.Average, stats.Count
	}
	if reviews, err := a.store.ListGameReviews(g.ID, reviewListDefault); err == nil && reviews != nil {
		data.Reviews = reviews
	}
	if tags, err := a.store.GameTagsFor(g); err == nil && tags != nil {
		data.Tags = tags
	}
	if page, _, err := a.store.GetGameSourcePage(g.ID); err == nil {
		data.SourcePage = page
	}
	data.CustomCover = a.store.HasGameCover(g.ID)
	if a.gameDetailCache != nil {
		a.gameDetailCache.Put(key, data, 0)
	}
	return data
}
