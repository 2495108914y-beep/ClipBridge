package app.clipbridge;

import android.app.*;
import android.content.*;
import android.content.pm.ServiceInfo;
import android.media.*;
import android.media.session.*;
import android.os.*;
import java.io.*;
import java.net.SocketTimeoutException;
import java.util.concurrent.*;
import javax.net.ssl.SSLSocket;

/** Explicit LAN playback. The Android foreground service never records or starts from boot. */
public final class AudioPlaybackService extends Service {
    static final String START="app.clipbridge.AUDIO_START", STOP="app.clipbridge.AUDIO_STOP";
    static final String START_EPOCH="app.clipbridge.AUDIO_START_EPOCH";
    private static final String CHANNEL="computer_audio";
    private static final int NOTICE=23;
    private static final long WAKE_MS=5*60*1000L;
    private static final long WAKE_RENEW=3*60*1000L;
    static volatile AudioPlaybackService instance;
    static String lastStatus="";
    private final Handler ui=new Handler(Looper.getMainLooper());
    private final Object focusGuard=new Object();
    private final ScheduledExecutorService pulse=Executors.newSingleThreadScheduledExecutor(r->new Thread(r,"AudioPulse"));
    private final AudioAttributes attributes=new AudioAttributes.Builder()
        .setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MUSIC).build();
    private volatile boolean active;
    private volatile SSLSocket stream;
    private SyncService owner;
    private SSLSocket clipSocket;
    private volatile AudioControl.Attempt autoAttempt;
    private volatile boolean audioJoined;
    private Thread worker;
    private NotificationManager notifications;
    private AudioManager audio;
    private AudioFocusRequest heldFocus;
    private PowerManager.WakeLock wake;
    private MediaSession media;
    private boolean noisyRegistered;
    private String state="正在连接电脑音频";
    private final BroadcastReceiver noisy=new BroadcastReceiver(){
        @Override public void onReceive(Context c,Intent i) {
            if(AudioManager.ACTION_AUDIO_BECOMING_NOISY.equals(i.getAction())) finish("音频输出设备已断开");
        }
    };
    private final Runnable observe=new Runnable(){
        public void run() {
            if(!active) return;
            if(!valid()) { finish("剪贴板连接已断开，声音已停止"); return; }
            if(!canNotify(AudioPlaybackService.this)) { finish("系统通知已关闭，声音已停止"); return; }
            ui.postDelayed(this,20000L);
        }
    };
    private final Runnable renew=new Runnable(){
        public void run() {
            if(!valid()) return;
            try { wake.acquire(WAKE_MS); } catch(RuntimeException ignored) {}
            ui.postDelayed(this,WAKE_RENEW);
        }
    };
    static boolean running() { return instance!=null && instance.active; }
    static String status() { return running()?instance.state:lastStatus; }
    static boolean canNotify(Context c) {
        NotificationManager nm=c.getSystemService(NotificationManager.class);
        NotificationChannel channel=nm.getNotificationChannel(CHANNEL);
        return SyncService.notificationsOK(c) && (channel==null || channel.getImportance()!=NotificationManager.IMPORTANCE_NONE);
    }
    static void stopWith(SyncService who,SSLSocket connection) {
        AudioPlaybackService s=instance;
        if(s!=null && s.owner==who && (connection==null || s.clipSocket==connection))
            s.finish("剪贴板连接已停止，声音已停止");
    }
    static void reply(SyncService owner,SSLSocket socket,org.json.JSONObject packet) {
        AudioPlaybackService s=instance;
        if(s==null || !s.active || s.owner!=owner || s.clipSocket!=socket || !s.valid())return;
        AudioControl.Attempt attempt=s.autoAttempt;
        if(attempt!=null)attempt.reply(packet);
    }
    private boolean valid() { return active && owner!=null && owner.session()==clipSocket; }
    @Override public void onCreate() {
        super.onCreate();
        audio=getSystemService(AudioManager.class);
        notifications=getSystemService(NotificationManager.class);
        notifications.createNotificationChannel(new NotificationChannel(CHANNEL,"电脑声音播放",NotificationManager.IMPORTANCE_LOW));
        wake=getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK,"ClipBridge:ComputerAudio");
        wake.setReferenceCounted(false);
    }
    @Override public int onStartCommand(Intent intent,int flags,int startId) {
        if(intent!=null && STOP.equals(intent.getAction())) { finish("电脑声音已停止"); return START_NOT_STICKY; }
        if(active) return START_NOT_STICKY;
        if(intent==null || !START.equals(intent.getAction())) { stopSelf(); return START_NOT_STICKY; }
        owner=SyncService.instance;
        final String tappedEpoch=intent.getStringExtra(START_EPOCH);
        clipSocket=owner==null?null:owner.boundSession(tappedEpoch);
        boolean auto=Wire.audioAuto(clipSocket);
        state=auto?"正在请求电脑开启声音":"正在连接电脑音频";
        try {
            if(Build.VERSION.SDK_INT>=29) startForeground(NOTICE,notification(),ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK);
            else startForeground(NOTICE,notification());
        } catch(RuntimeException e) { finish("系统不允许启动后台音频"); return START_NOT_STICKY; }
        KeyguardManager lock=getSystemService(KeyguardManager.class);
        if(clipSocket==null || owner.boundSession(tappedEpoch)!=clipSocket) {
            finish("连接已变更，请重新点接收电脑声音");
            return START_NOT_STICKY;
        }
        if(owner.audioPeer()==null || lock.isKeyguardLocked() || lock.isDeviceLocked() || !canNotify(this) || pulse.isShutdown()) {
            finish("请解锁并连接剪桥，允许常驻通知后再接收声音");
            return START_NOT_STICKY;
        }
        Wire.Peer peer=owner.audioPeer();
        active=true; instance=this; lastStatus="";
        try {
            IntentFilter filter=new IntentFilter(AudioManager.ACTION_AUDIO_BECOMING_NOISY);
            if(Build.VERSION.SDK_INT>=33) registerReceiver(noisy,filter,Context.RECEIVER_NOT_EXPORTED);
            else registerReceiver(noisy,filter);
            noisyRegistered=true;
        } catch(RuntimeException ignored){}
        if(auto && valid()){
            // Main-thread start/cancel ordering and the control writer queue
            // keep a cancellation behind its request, on this one socket.
            AudioControl.Attempt a=new AudioControl.Attempt();
            autoAttempt=a;
            owner.audioControl(clipSocket,AudioControl.START,a.id);
        }
        ui.postDelayed(observe,1500L);
        worker=new Thread(()->play(peer),"ComputerAudio"); worker.start();
        SyncService.changed();
        return START_NOT_STICKY;
    }
    private Notification notification() {
        Intent open=new Intent(this,MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP|Intent.FLAG_ACTIVITY_SINGLE_TOP);
        int flags=PendingIntent.FLAG_IMMUTABLE|PendingIntent.FLAG_UPDATE_CURRENT;
        PendingIntent openPi=PendingIntent.getActivity(this,25,open,flags);
        PendingIntent stopPi=PendingIntent.getService(this,26,new Intent(this,AudioPlaybackService.class).setAction(STOP),flags);
        Notification.Builder b=new Notification.Builder(this,CHANNEL).setSmallIcon(R.drawable.ic_audio)
            .setContentTitle("剪桥 · 电脑声音").setContentText(state).setColor(0xFF56E6CA)
            .setOngoing(true).setOnlyAlertOnce(true).setShowWhen(false).setContentIntent(openPi)
            .setVisibility(Notification.VISIBILITY_PRIVATE).setCategory(Notification.CATEGORY_TRANSPORT)
            .addAction(new Notification.Action.Builder((android.graphics.drawable.Icon)null,"停止",stopPi).build());
        if(media!=null) b.setStyle(new Notification.MediaStyle().setMediaSession(media.getSessionToken()).setShowActionsInCompactView(0));
        if(Build.VERSION.SDK_INT>=31) b.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        return b.build();
    }
    private boolean focus() {
        synchronized(focusGuard) {
            if(!valid()) return false;
            AudioFocusRequest request=new AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                .setAudioAttributes(attributes).setWillPauseWhenDucked(true)
                .setOnAudioFocusChangeListener(change->{
                    if(change==AudioManager.AUDIOFOCUS_LOSS || change==AudioManager.AUDIOFOCUS_LOSS_TRANSIENT ||
                       change==AudioManager.AUDIOFOCUS_LOSS_TRANSIENT_CAN_DUCK) finish("其他应用接管声音，本次播放已停止");
                },ui).build();
            if(audio.requestAudioFocus(request)!=AudioManager.AUDIOFOCUS_REQUEST_GRANTED) return false;
            heldFocus=request; return true;
        }
    }
    private void nowPlaying(int rate) {
        if(!valid()) return;
        state="正在播放 · "+(rate/1000.0)+" kHz";
        try {
            media=new MediaSession(this,"ClipBridgeComputerAudio");
            media.setCallback(new MediaSession.Callback(){
                @Override public void onStop(){finish("电脑声音已停止");}
                @Override public void onPause(){finish("电脑声音已停止");}
            },ui);
            media.setMetadata(new MediaMetadata.Builder().putString(MediaMetadata.METADATA_KEY_TITLE,"电脑声音").build());
            media.setPlaybackState(new PlaybackState.Builder()
                .setActions(PlaybackState.ACTION_STOP|PlaybackState.ACTION_PAUSE)
                .setState(PlaybackState.STATE_PLAYING,PlaybackState.PLAYBACK_POSITION_UNKNOWN,1f).build());
            media.setActive(true);
        } catch(RuntimeException ignored){}
        renew.run();
        try { notifications.notify(NOTICE,notification()); } catch(RuntimeException ignored){}
        SyncService.changed();
    }
    private void play(Wire.Peer peer) {
        SSLSocket socket=null;
        AudioTrack track=null;
        String message="电脑暂未开启声音或网络不可用";
        try {
            if(!valid()) return;
            AudioControl.Attempt a=autoAttempt;
            String proofId=null;
            if(a!=null) {
                AudioControl.Result result=a.await();
                if(!valid())return;
                if(result==AudioControl.Result.PREPARED_WITH_PROOF)proofId=a.id;
                else if(result!=AudioControl.Result.PREPARED){
                    message=result==AudioControl.Result.DENIED?
                        "电脑未允许自动开启。可在 Windows 允许手机请求，或手动开启声音后再试。":
                        result==AudioControl.Result.UNSUPPORTED?"电脑返回的声音确认不受支持，未开始播放。":
                        "等待电脑开启声音超时，未开始播放。";
                    return;
                }
            }
            if(!valid())return;
            socket=AudioWire.open(peer,prepared->{
                stream=prepared;
                if(!valid()) close(prepared);
            });
            if(!valid()) return;
            AudioWire.authenticate(socket,peer,proofId);
            final SSLSocket heartbeatSocket=socket;
            final OutputStream audioOut=socket.getOutputStream();
            final Object controls=new Object();
            final boolean readySupported=Wire.audioReady(clipSocket);
            pulse.scheduleWithFixedDelay(()->{
                try {
                    if(valid()) {
                        synchronized(controls) { if(valid()) AudioWire.heartbeat(audioOut); }
                    } else close(heartbeatSocket);
                }
                catch(IOException e) { close(heartbeatSocket); }
            },1,2,TimeUnit.SECONDS);
            DataInputStream input=new DataInputStream(new BufferedInputStream(socket.getInputStream(),32768));
            int rate=AudioWire.readRate(input);
            audioJoined=true;
            socket.setSoTimeout(9000);
            if(!valid()) return;
            if(!focus()) { message="系统音频正被占用，播放未启动"; return; }
            int min=AudioTrack.getMinBufferSize(rate,AudioFormat.CHANNEL_OUT_STEREO,AudioFormat.ENCODING_PCM_16BIT);
            if(min<=0) { message="手机不支持电脑当前的音频格式"; return; }
            AudioFormat format=new AudioFormat.Builder().setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                .setSampleRate(rate).setChannelMask(AudioFormat.CHANNEL_OUT_STEREO).build();
            track=new AudioTrack.Builder().setAudioAttributes(attributes).setAudioFormat(format)
                .setTransferMode(AudioTrack.MODE_STREAM).setBufferSizeInBytes(Math.max(min,(rate*4*60)/1000)).build();
            if(track.getState()!=AudioTrack.STATE_INITIALIZED) { message="手机音频输出初始化失败"; return; }
            if(!valid()) return;
            track.play(); ui.post(()->nowPlaying(rate));
            message="电脑声音已断开";
            byte[] frame=new byte[AudioWire.FRAME_CAP];
            boolean readySent=false;
            while(valid()) {
                int size=AudioWire.readFrame(input,frame), at=0;
                while(at<size && valid()) {
                    int n=track.write(frame,at,size-at,AudioTrack.WRITE_NON_BLOCKING);
                    if(n<0) throw new IOException("Audio output unavailable");
                    if(n==0) Thread.sleep(4L);
                    else {
                        if(readySupported && !readySent && AudioWire.hasSignal(frame,at,n)) synchronized(controls) {
                            if(valid()) {
                                AudioWire.playbackReady(audioOut);
                                readySent=true;
                            }
                        }
                        at+=n;
                    }
                }
            }
        } catch(SocketTimeoutException e) { message="未收到电脑声音，已停止"; }
        catch(Exception ignored) { /* no keys, socket payloads or PCM in logs */ }
        finally {
            close(socket);
            if(track!=null) {
                try { track.pause(); track.flush(); } catch(RuntimeException ignored){}
                try { track.stop(); } catch(RuntimeException ignored){}
                try { track.release(); } catch(RuntimeException ignored){}
            }
            final String why=message;
            ui.post(()->{ if(active) finish(why); });
        }
    }
    private static void close(SSLSocket s) { if(s!=null) try { s.close(); } catch(IOException ignored){} }
    void finish(String reason) {
        lastStatus=reason;
        release();
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
    }
    private void release() {
        active=false;
        if(instance==this) instance=null;
        AudioControl.Attempt a=autoAttempt;
        autoAttempt=null;
        if(a!=null){
            a.cancel();
            if(!audioJoined && owner!=null) owner.audioControl(clipSocket,AudioControl.CANCEL,a.id);
        }
        ui.removeCallbacksAndMessages(null);
        if(worker!=null) worker.interrupt();
        pulse.shutdownNow();
        SSLSocket s=stream;
        if(s!=null) new Thread(()->close(s),"AudioClose").start();
        stream=null;
        synchronized(focusGuard) {
            if(heldFocus!=null) {
                try { audio.abandonAudioFocusRequest(heldFocus); } catch(RuntimeException ignored){}
                heldFocus=null;
            }
        }
        if(media!=null) {
            try { media.release(); } catch(RuntimeException ignored){} media=null;
        }
        if(wake!=null && wake.isHeld()) try { wake.release(); } catch(RuntimeException ignored){}
        if(noisyRegistered) {
            try { unregisterReceiver(noisy); } catch(RuntimeException ignored){} noisyRegistered=false;
        }
        SyncService.changed();
    }
    @Override public IBinder onBind(Intent i) { return null; }
    @Override public void onDestroy() { release(); super.onDestroy(); }
}
