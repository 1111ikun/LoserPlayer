#include <jni.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "liblosernet.h"

static char app_root[2048];
static int cache_tier;
#define METHOD(name) Java_dev_loser_player_Native_##name

// Java strings use modified UTF-8. Pass JSON and text as UTF-8 bytes to keep
// non-BMP titles, passwords and file names unchanged in both directions.
static char *from_bytes(JNIEnv *env, jbyteArray b) {
    if (!b) return NULL;
    jsize n = (*env)->GetArrayLength(env, b);
    char *s = calloc((size_t)n + 1, 1);
    if (s) (*env)->GetByteArrayRegion(env,b,0,n,(jbyte *)s);
    return s;
}
static jbyteArray bytes(JNIEnv *env, const char *s, int n) {
    if (!s || n < 0) return NULL;
    jbyteArray out = (*env)->NewByteArray(env,n);
    if (out && n) (*env)->SetByteArrayRegion(env,out,0,n,(const jbyte *)s);
    return out;
}
JNIEXPORT jboolean JNICALL METHOD(setup)(JNIEnv *env, jobject obj, jbyteArray root, jbyteArray tmp, jbyteArray zone, jbyteArray key, jint device, jint tier) {
    if (!key || (*env)->GetArrayLength(env,key)!=32) return JNI_FALSE;
    char *r=from_bytes(env,root), *c=from_bytes(env,tmp), *z=from_bytes(env,zone), *k=from_bytes(env,key);
    int ok= r && c && z && k && LPAndroidInit(r,c,z,k,device,tier);
    if(ok)cache_tier=tier;
    if(ok)snprintf(app_root,sizeof(app_root),"%s",r);
    free(r); free(c); free(z);
    if (k) { volatile char *p=k; for (int i=0;i<32;i++) p[i]=0; free(k); }
    return ok ? JNI_TRUE:JNI_FALSE;
}
JNIEXPORT jbyteArray JNICALL METHOD(request)(JNIEnv *env,jobject obj,jbyteArray cmd,jboolean image) {
    char *in=from_bytes(env,cmd);
    if (!in) return NULL;
    int n=0;
    char *answer=image ? LPImage(in,&n) : LPCall(in);
    free(in);
    if (!answer) return NULL;
    jbyteArray out=bytes(env,answer,image?n:(int)strlen(answer));
    LPFree(answer);
    return out;
}
JNIEXPORT jint JNICALL METHOD(read)(JNIEnv *env,jobject obj,jlong key,jlong off,jobject buffer,jint length) {
    if(!buffer || length<=0 || (*env)->GetDirectBufferCapacity(env,buffer)<length) return -1;
    return LPRead(key,off,(*env)->GetDirectBufferAddress(env,buffer),length);
}
JNIEXPORT void JNICALL METHOD(cancel)(JNIEnv *env,jobject obj,jlong key) { LPCancel(key); }

#ifdef HAVE_MPV
#include "include-mpv/client.h"
#ifdef LP_NATIVE_TEST
#include <android/log.h>
#define TRACE(...) __android_log_print(ANDROID_LOG_DEBUG,"LPtest",__VA_ARGS__)
#endif
#include "include-mpv/stream_cb.h"
extern int av_jni_set_java_vm(void *,void *);
#include "renderer.inc"
typedef struct { int64_t key, pos, size; } Stream;
static int64_t read_data(void *cookie,char *data,uint64_t count) {
    Stream *s=cookie;
    if(!count||s->pos>=s->size) return 0;
    int n=LPRead(s->key,s->pos,data,count>1048576?1048576:(int)count);
    if(n>0) s->pos+=n;
    return n;
}
static int64_t seek_data(void *cookie,int64_t pos) {
    Stream *s=cookie;
    if(pos<0||pos>s->size) return -1;
    return s->pos=pos;
}
static int64_t size_data(void *cookie) {return ((Stream *)cookie)->size;}
static int open_data(void *opaque, char *uri, mpv_stream_cb_info *info) {
    Session *s=opaque;
    if(strcmp(uri,"lpmedia://video")) return MPV_ERROR_LOADING_FAILED;
    Stream *reader=calloc(1,sizeof(*reader));
    if(!reader) return MPV_ERROR_NOMEM;
    reader->key=s->key; reader->size=s->size;
    *info=(mpv_stream_cb_info){.cookie=reader,.read_fn=read_data,.seek_fn=seek_data,.size_fn=size_data,.close_fn=free};
    return 0;
}
static void destroy(JNIEnv *env,Session *session) {
    if(!session)return;
    stop_render(session);
    if(session->handle)mpv_terminate_destroy(session->handle);
    free(session);
}
JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *vm,void *r) {
    av_jni_set_java_vm(vm,NULL);
    return JNI_VERSION_1_6;
}
#endif
JNIEXPORT jboolean JNICALL METHOD(hasMpv)(JNIEnv *env,jobject obj) {
#ifdef HAVE_MPV
    return JNI_TRUE;
#else
    return JNI_FALSE;
#endif
}
JNIEXPORT jlong JNICALL METHOD(create)(JNIEnv *env,jobject obj,jobject surface,jint w,jint h,jlong key,jlong size,jlong pos,jboolean soft,jboolean sdr) {
#ifdef HAVE_MPV
    Session *s=calloc(1,sizeof(*s));
    if(!s || !surface) { free(s); return 0; }
    s->key=key; s->size=size;
    mpv_handle *p=s->handle=mpv_create();
    pthread_mutex_init(&s->lock,NULL);
    pthread_cond_init(&s->cond,NULL);
    s->window=ANativeWindow_fromSurface(env,surface);
    if(!p || !s->window)goto fail;
    #ifdef LP_NATIVE_TEST
    mpv_request_log_messages(p,"info");
    #endif
    #define OPTION(k,v) mpv_set_option_string(p,k,v)
    OPTION("config","no"); OPTION("terminal","no"); OPTION("load-scripts","no");
    OPTION("ytdl","no"); OPTION("osc","no"); OPTION("osd-level","0");
    OPTION("sub-auto","no"); OPTION("audio-file-auto","no");
    OPTION("access-references","no"); OPTION("load-unsafe-playlists","no");
    OPTION("vo","libmpv"); OPTION("ao","audiotrack,opensles");
    OPTION("hwdec",soft?"no":"mediacodec-copy,auto-safe"); OPTION("vd-lavc-threads","0");
    OPTION("framedrop","vo"); OPTION("vd-lavc-software-fallback","3");
    OPTION("scale","bilinear"); OPTION("dscale","bilinear"); OPTION("cscale","bilinear");
    char fonts[2080];
    snprintf(fonts,sizeof(fonts),"%s/fonts",app_root);
    OPTION("config-dir",app_root); OPTION("sub-fonts-dir",fonts);
    OPTION("sub-ass-override","no"); OPTION("sub-font","WenQuanYi Zen Hei");
    OPTION("sub-font-size","42"); OPTION("embeddedfonts","yes");
    OPTION("cache","yes"); OPTION("cache-on-disk","no"); OPTION("cache-pause-initial","no");
    OPTION("demuxer-max-bytes",cache_tier==1 ? "12MiB" : cache_tier==2 ? "16MiB" : "20MiB");
    OPTION("demuxer-max-back-bytes",cache_tier==1 ? "2MiB" : cache_tier==2 ? "3MiB" : "4MiB");
    OPTION("demuxer-readahead-secs","8"); OPTION("idle","yes");
    // An explicit zero makes mpv seek and may fetch trailing MKV Cues before playback.
    if(pos>0){
        char start[48];
        snprintf(start,sizeof(start),"%lld.%03lld",(long long)(pos/1000),(long long)(pos%1000));
        OPTION("start",start);
    }
    if(sdr){OPTION("target-trc","bt.1886");OPTION("target-prim","bt.709");}
    if(mpv_initialize(p)<0 || mpv_stream_cb_add_ro(p,"lpmedia",s,open_data)<0)goto fail;
    if(!start_render(s))goto fail;
    const char *cmd[]={"loadfile","lpmedia://video",NULL};
    if(mpv_command_async(p,1,cmd)<0)goto fail;
    return (jlong)(intptr_t)s;
fail:
    destroy(env,s);
#endif
    return 0;
}
JNIEXPORT jint JNICALL METHOD(events)(JNIEnv *env,jobject obj,jlong ptr) {
    int bits=0;
#ifdef HAVE_MPV
    Session *s=(Session *)(intptr_t)ptr;
    pthread_mutex_lock(&s->lock);
    if(s->failed)bits|=8;
    pthread_mutex_unlock(&s->lock);
    for (int i=0;i<96;i++) {
        mpv_event *e=mpv_wait_event(s->handle,0);
        if(e->event_id==MPV_EVENT_NONE) break;
        #ifdef LP_NATIVE_TEST
        if(e->event_id==MPV_EVENT_LOG_MESSAGE) {
            mpv_event_log_message *line=e->data;
            TRACE("%s %s",line->prefix,line->text);
        }
        if(e->event_id==MPV_EVENT_END_FILE)TRACE("end error %d",((mpv_event_end_file*)e->data)->error);
        #endif
        if(e->event_id==MPV_EVENT_FILE_LOADED)bits|=1;
        if(e->event_id==MPV_EVENT_PLAYBACK_RESTART)bits|=2;
        if(e->event_id==MPV_EVENT_COMMAND_REPLY && e->reply_userdata==1 && e->error<0)bits|=8;
        if(e->event_id==MPV_EVENT_END_FILE) {
            mpv_event_end_file *end=e->data;
            if(end->reason==MPV_END_FILE_REASON_EOF)bits|=4;
            if(end->reason==MPV_END_FILE_REASON_ERROR)bits|=8;
        }
    }
#endif
    return bits;
}
JNIEXPORT jbyteArray JNICALL METHOD(property)(JNIEnv *env,jobject obj,jlong ptr,jstring name) {
#ifdef HAVE_MPV
    Session *s=(Session *)(intptr_t)ptr;
    const char *key=(*env)->GetStringUTFChars(env,name,NULL);
    if(!key)return NULL;
    char *text=mpv_get_property_string(s->handle,key);
    (*env)->ReleaseStringUTFChars(env,name,key);
    if(!text)return NULL;
    jbyteArray out=bytes(env,text,(int)strlen(text));
    mpv_free(text);
    return out;
#else
    return NULL;
#endif
}
JNIEXPORT void JNICALL METHOD(command)(JNIEnv *env,jobject obj,jlong ptr,jobjectArray parts) {
#ifdef HAVE_MPV
    Session *s=(Session *)(intptr_t)ptr;
    int n=(*env)->GetArrayLength(env,parts);
    if(n<=0 || n>12)return;
    char *args[13]={0};
    for(int i=0;i<n;i++){
        jbyteArray element=(*env)->GetObjectArrayElement(env,parts,i);
        args[i]=from_bytes(env,element);
        if(!args[i])goto done;
    }
    if(n==1 && !strcmp(args[0],"redraw"))redraw(s);
    else mpv_command_async(s->handle,2,(const char **)args);
done:
    for(int i=0;i<n;i++)free(args[i]);
#endif
}
JNIEXPORT void JNICALL METHOD(release)(JNIEnv *env,jobject obj,jlong ptr) {
#ifdef HAVE_MPV
    destroy(env,(Session *)(intptr_t)ptr);
#endif
}
