#pragma once
#include <stdint.h>
int lp_setup(const char *home, const char *cache, const char *timezone, const uint8_t *key);
char *lp_request(const char *request);
char *lp_image(const char *request, int *length);
void lp_release(char *pointer);
void lp_cancel(int64_t key);

void *lp_player_create(void *layer, int64_t key, int64_t size, double start, int software, int sdr, const char *fonts);
void lp_player_destroy(void *player);
int lp_player_events(void *player);
int lp_player_frame(void *player, int w, int h, void *pixels);
double lp_player_number(void *player, const char *name);
char *lp_player_string(void *player, const char *name);
void lp_player_command(void *player, const char *cmd, const char *param, const char *option);
