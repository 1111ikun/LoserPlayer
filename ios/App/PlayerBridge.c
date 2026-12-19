#include "PlayerBridge.h"
#include "libloser.h"
#include <Libmpv/mpv/client.h>
#include <Libmpv/mpv/stream_cb.h>
#include <Libmpv/mpv/render.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

int lp_setup(const char *home, const char *cache, const char *timezone, const uint8_t *key) {
    return LPiOSInit((char *)home, (char *)cache, (char *)timezone, (char *)key);
}
char *lp_request(const char *request) { return LPCall((char *)request); }
char *lp_image(const char *request, int *length) { return LPImage((char *)request, length); }
void lp_release(char *pointer) { LPFree(pointer); }
void lp_cancel(int64_t key) { LPCancel(key); }

// Each demuxer gets an independent cursor. The Go session owns the only
// connection to the media source and applies the selected route on redirects.
typedef struct { int64_t key, length, position; } Cursor;
typedef struct { mpv_handle *mpv; mpv_render_context *render; Cursor source; } Player;

static int64_t read_video(void *context, char *dest, uint64_t count) {
    Cursor *c = context;
    if (!count || c->position >= c->length) return 0;
    int n = LPRead(c->key, c->position, dest, count > 1048576 ? 1048576 : (int)count);
    if (n > 0) c->position += n;
    return n;
}
static int64_t seek_video(void *context, int64_t position) {
    Cursor *c = context;
    if (position < 0 || position > c->length) return -1;
    c->position = position;
    return position;
}
static int64_t size_video(void *context) { return ((Cursor *)context)->length; }
static int open_video(void *context, char *uri, mpv_stream_cb_info *info) {
    if (strcmp(uri, "lpmedia://video")) return MPV_ERROR_LOADING_FAILED;
    Cursor *cursor = malloc(sizeof(*cursor));
    if (!cursor) return MPV_ERROR_NOMEM;
    *cursor = *(Cursor *)context;
    *info = (mpv_stream_cb_info){.cookie=cursor, .read_fn=read_video, .seek_fn=seek_video,
        .size_fn=size_video, .close_fn=free};
    return 0;
}

void lp_player_destroy(void *handle) {
    Player *player = handle;
    if (!player) return;
    if (player->render) mpv_render_context_free(player->render);
    if (player->mpv) mpv_terminate_destroy(player->mpv);
    free(player);
}

void *lp_player_create(void *layer, int64_t key, int64_t size, double start, int software, int sdr, const char *fonts) {
    if (size <= 0) return NULL;
    Player *player = calloc(1, sizeof(*player));
    if (!player) return NULL;
    player->source = (Cursor){key, size, 0};
    mpv_handle *mpv = player->mpv = mpv_create();
    if (!mpv) { free(player); return NULL; }
    int64_t window = (intptr_t)layer;
    if (layer && mpv_set_option(mpv, "wid", MPV_FORMAT_INT64, &window) < 0) goto failed;
    const char *settings[][2] = {
        {"config","no"},{"terminal","no"},{"idle","yes"},{"vo",layer ? "gpu-next" : "libmpv"},
        {"hwdec", !layer || software ? "no" : "videotoolbox"},
        {"vd-lavc-software-fallback","3"},{"sub-auto","no"},{"audio-file-auto","no"},
        {"access-references","no"},{"load-unsafe-playlists","no"},{"embeddedfonts","yes"},
        {"sub-ass-override","no"},{"cache","yes"},{"cache-on-disk","no"},
        {"cache-pause-initial","no"},{"demuxer-max-bytes","24MiB"},
        {"demuxer-max-back-bytes","4MiB"},{"demuxer-readahead-secs","8"}
    };
    for (size_t i=0; i<sizeof(settings)/sizeof(*settings); i++)
        mpv_set_option_string(mpv, settings[i][0], settings[i][1]);
    if (fonts && *fonts) {
        mpv_set_option_string(mpv, "sub-fonts-dir", fonts);
        mpv_set_option_string(mpv, "sub-font", "WenQuanYi Zen Hei");
    }
    if (layer) {
        mpv_set_option_string(mpv, "gpu-api", "vulkan");
        mpv_set_option_string(mpv, "gpu-context", "moltenvk");
    }
    if (start > 0) {
        char timestamp[64];
        snprintf(timestamp, sizeof(timestamp), "%.3f", start);
        mpv_set_option_string(mpv, "start", timestamp);
    }
    if (sdr) {
        mpv_set_option_string(mpv,"target-trc","bt.1886");
        mpv_set_option_string(mpv,"target-prim","bt.709");
    }
    if (mpv_initialize(mpv) < 0 ||
        mpv_stream_cb_add_ro(mpv, "lpmedia", &player->source, open_video) < 0) goto failed;
    if (!layer) {
        mpv_render_param params[] = {
            {MPV_RENDER_PARAM_API_TYPE, (void *)MPV_RENDER_API_TYPE_SW},
            {0, NULL}
        };
        if (mpv_render_context_create(&player->render, mpv, params) < 0) goto failed;
    }
    const char *cmd[] = {"loadfile","lpmedia://video",NULL};
    if (mpv_command_async(mpv, 1, cmd) >= 0) return player;
failed:
    lp_player_destroy(player);
    return NULL;
}

// Simulator hosts without a Metal GPU can present decoded frames through
// Core Animation. The caller owns the aligned RGBX buffer and its lifetime.
int lp_player_frame(void *handle, int w, int h, void *pixels) {
    Player *p = handle;
    if (!p || !p->render || w < 1 || h < 1 || !pixels) return 0;
    if (!(mpv_render_context_update(p->render) & MPV_RENDER_UPDATE_FRAME)) return 0;
    int size[2] = {w, h};
    size_t stride = w * 4;
    int block = 0;
    mpv_render_param params[] = {
        {MPV_RENDER_PARAM_SW_SIZE, size}, {MPV_RENDER_PARAM_SW_FORMAT, "rgb0"},
        {MPV_RENDER_PARAM_SW_STRIDE, &stride}, {MPV_RENDER_PARAM_SW_POINTER, pixels},
        {MPV_RENDER_PARAM_BLOCK_FOR_TARGET_TIME, &block}, {0, NULL}
    };
    return mpv_render_context_render(p->render, params) >= 0;
}

int lp_player_events(void *handle) {
    int result = 0;
    for (;;) {
        mpv_event *e = mpv_wait_event(((Player *)handle)->mpv, 0);
        if (!e || e->event_id == MPV_EVENT_NONE) return result;
        if (e->event_id == MPV_EVENT_FILE_LOADED) result |= 1;
        if (e->event_id == MPV_EVENT_PLAYBACK_RESTART) result |= 2;
        if (e->event_id == MPV_EVENT_END_FILE) {
            int reason = ((mpv_event_end_file *)e->data)->reason;
            if (reason == MPV_END_FILE_REASON_EOF) result |= 4;
            if (reason == MPV_END_FILE_REASON_ERROR) result |= 8;
        }
        if (e->event_id == MPV_EVENT_COMMAND_REPLY && e->error < 0 && e->reply_userdata == 1) result |= 8;
    }
}
double lp_player_number(void *handle, const char *name) {
    double value = 0;
    mpv_get_property(((Player *)handle)->mpv, name, MPV_FORMAT_DOUBLE, &value);
    return value;
}
char *lp_player_string(void *handle, const char *name) {
    char *value = mpv_get_property_string(((Player *)handle)->mpv, name);
    char *copy = value ? strdup(value) : NULL;
    if (value) mpv_free(value);
    return copy;
}
void lp_player_command(void *handle, const char *cmd, const char *param, const char *option) {
    const char *args[] = {cmd,param,option,NULL};
    mpv_command_async(((Player *)handle)->mpv, 0, args);
}
