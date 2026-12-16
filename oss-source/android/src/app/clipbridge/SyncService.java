package app.clipbridge;

import android.Manifest;
import android.app.*;
import android.content.*;
import android.content.pm.PackageManager;
import android.os.*;
import android.net.Uri;
import android.widget.Toast;
import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicBoolean;
import javax.net.ssl.*;
import org.json.JSONObject;

/** Clipboard access and view updates on main. The network reader and writer never touch views. */
public final class SyncService extends Service {
    static final String OPEN_FILE="app.clipbridge.OPEN_FILE";
    private static final String QUICK_SESSION="clipbridge-quick-session";
    private static final String CHANNEL="bridge";
    private static final int NOTIFY=21;
    static SyncService instance;
    static Runnable onChange;
    private final Handler ui=new Handler(Looper.getMainLooper());
    private final ScheduledThreadPoolExecutor writer=new ScheduledThreadPoolExecutor(1);
    private final AtomicBoolean writing=new AtomicBoolean(false);
    private volatile boolean active, inboundOnly;
    private volatile SSLSocket live,opening;
    private static SyncService closing;
    private Runnable restart;
    String deviceCode="";
    // Android can deliver a new start before finishing the old Service.
    // Never reuse its shut-down writer or transfer workers across peers.
    static void startSelected(Context c) {
        Context app=c.getApplicationContext();
        String epoch=Vault.fileEpoch(app);
        if(epoch.isEmpty())return;
        Runnable start=()->{
            if(!epoch.equals(Vault.fileEpoch(app)) || !Preferences.get(app,Preferences.RUN))return;
            try {
                app.startForegroundService(new Intent(app,SyncService.class).putExtra("selectedEpoch",epoch));
            } catch(RuntimeException bad) {
                Preferences.set(app,Preferences.RUN,false);
                Toast.makeText(app,"未能启动连接，请回首页继续同步",Toast.LENGTH_SHORT).show();
            }
        };
        if(closing!=null)closing.restart=start;else start.run();
    }
    private volatile String sessionEpoch="";
    private final java.util.concurrent.locks.ReentrantLock wireLock=new java.util.concurrent.locks.ReentrantLock(true);
    private Transfers transfers;
    private Thread network;
    private Wire.Peer peer;
    private String fileEpoch="";
    Wire.Peer filePeer(SSLSocket expected) {
        return expected!=null && expected==session() && Wire.fileV2(expected) &&
            Wire.filePhonePin(expected)!=null && !fileEpoch.isEmpty() &&
            fileEpoch.equals(Vault.fileEpoch(this)) && peer!=null && peer.mode()==Vault.mode(this) &&
            expected==session() ? peer : null;
    }
    private ClipboardManager clipboard;
    private KeyguardManager keyguard;
    private NotificationManager notifications;
    String status="正在连接", event="连上后可手动发送";
    private String fallback;
    private final Runnable expire=()->{ fallback=null; refresh(); };

    static boolean receiveOnly(Context c) {
        return c.getSharedPreferences("mode",MODE_PRIVATE).getBoolean("receiveOnly",false);
    }
    static boolean setReceiveOnly(Context c,boolean value) {
        if(!c.getSharedPreferences("mode",MODE_PRIVATE).edit().putBoolean("receiveOnly",value).commit()) return false;
        SyncService service=instance;
        if(service!=null) {
            service.inboundOnly=value;
            if(service.online()) service.event=value?"仅接收电脑文本":"需要时手动发送剪贴板";
            service.refresh();
        }
        return true;
    }
    static boolean notificationsOK(Context c) {
        NotificationManager nm=c.getSystemService(NotificationManager.class);
        NotificationChannel ch=nm.getNotificationChannel(CHANNEL);
        return nm.areNotificationsEnabled() && (ch==null || ch.getImportance()!=NotificationManager.IMPORTANCE_NONE)
                && (Build.VERSION.SDK_INT<33 || c.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)==PackageManager.PERMISSION_GRANTED);
    }
    boolean online() { return active && live!=null; }
    boolean pending() { return fallback!=null; }
    SSLSocket session() { return active?live:null; }
    String remoteName() { return Wire.deviceName(session()); }
    Wire.Peer audioPeer() { return Wire.audioPeer(session(),peer); }
    String sessionId() {
        SSLSocket current=session();
        String epoch=sessionEpoch;
        return current!=null && session()==current ? epoch : "";
    }
    SSLSocket boundSession(String epoch) {
        SSLSocket current=session();
        return current!=null && epoch!=null && !epoch.isEmpty() && epoch.equals(sessionEpoch) &&
            session()==current ? current : null;
    }
    Transfers files() { return transfers; }
    void fileStatus(String msg) { event=msg; refresh(); }
    boolean fileWrite(SSLSocket sock,JSONObject obj) {
        if(!active || live!=sock) return false;
        wireLock.lock();
        try {
            if(!active || live!=sock) return false;
            Wire.send(sock.getOutputStream(),obj);
            return true;
        } catch(IOException e) {
            close(sock); return false;
        } finally { wireLock.unlock(); }
    }
    void audioControl(SSLSocket sock,String type,String id) {
        if(session()!=sock || !Wire.audioAuto(sock) || writer.getQueue().size()>=24)return;
        try {
            JSONObject packet=AudioControl.request(type,id);
            writer.execute(()->fileWrite(sock,packet));
        } catch(org.json.JSONException | java.util.concurrent.RejectedExecutionException ignored){}
    }
    void fileControl(SSLSocket sock,JSONObject obj) {
        if(!active || live!=sock) return;
        if(writer.getQueue().size()>=24) { close(sock); return; }
        try { writer.execute(()->fileWrite(sock,obj)); }
        catch(RejectedExecutionException ignored){}
    }
    private boolean locked() { return keyguard.isDeviceLocked() || keyguard.isKeyguardLocked(); }
    static void changed() { if(onChange!=null) onChange.run(); }
    private static Uri quickScope(String epoch) {
        return new Uri.Builder().scheme(QUICK_SESSION).authority("notification").appendPath(epoch).build();
    }
    // Only the live authenticated connection that issued the notification
    // can receive a notification-selected clip or file.
    String quickSession(Intent intent) {
        String epoch=sessionId();
        return !epoch.isEmpty() && intent!=null && quickScope(epoch).equals(intent.getData())?epoch:"";
    }
    private Notification.Action quickAction(Class<? extends Activity> cls,int request,String title,String epoch) {
        Intent dest=new Intent(this,cls).setData(quickScope(epoch))
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK|Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS);
        PendingIntent action=PendingIntent.getActivity(this,request,dest,PendingIntent.FLAG_IMMUTABLE);
        Notification.Action.Builder b=new Notification.Action.Builder((android.graphics.drawable.Icon)null,title,action);
        if(Build.VERSION.SDK_INT>=31) b.setAuthenticationRequired(true);
        return b.build();
    }
    private Notification card() {
        int flags=PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        Intent open=new Intent(this,MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP|Intent.FLAG_ACTIVITY_SINGLE_TOP);
        PendingIntent home=PendingIntent.getActivity(this,1,open,flags);
        String epoch=sessionId();
        boolean connected=!epoch.isEmpty();
        Wire.Mode mode=Vault.mode(this);
        String waiting=mode==Wire.Mode.VPN?"请保持两端的私有 VPN 已连接":
            mode==Wire.Mode.RELAY?"等待电脑通过公网中继连接":"请保持与电脑连接同一局域网";
        Notification.Builder b=new Notification.Builder(this,CHANNEL)
            .setSmallIcon(R.drawable.ic_notify).setColor(0xFF34DCCA)
            .setContentTitle("剪桥  ·  "+status)
            .setContentText(transfers!=null && transfers.pending()!=null?"有文件待确认，点击打开剪桥":pending()?"若未写入，点此打开剪桥重试":(connected?(inboundOnly?"仅接收电脑文本，仍可发送文件":"点下方按钮发送，或打开剪桥暂停"):waiting))
            .setVisibility(Notification.VISIBILITY_PRIVATE).setOngoing(true).setOnlyAlertOnce(true)
            .setShowWhen(false).setContentIntent(home).setCategory(Notification.CATEGORY_SERVICE);
        if(connected && transfers!=null) transfers.decorate(b);
        if(Build.VERSION.SDK_INT>=31) b.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        if(connected) {
            b.addAction(quickAction(QuickSendActivity.class,2,"发送剪贴板",epoch));
            b.addAction(quickAction(QuickFileActivity.class,3,"发送文件",epoch));
        }
        return b.build();
    }
    void fileProgress() { refresh(); }
    private void refresh() {
        if(active) {
            try { notifications.notify(NOTIFY,card()); } catch(RuntimeException ignored) {}
            changed();
        }
    }
    @Override public void onCreate() {
        super.onCreate();
        notifications=getSystemService(NotificationManager.class);
        notifications.createNotificationChannel(new NotificationChannel(CHANNEL,"剪贴板同步",NotificationManager.IMPORTANCE_LOW));
        clipboard=getSystemService(ClipboardManager.class);
        keyguard=getSystemService(KeyguardManager.class);
    }
    @Override public int onStartCommand(Intent intent,int flags,int id) {
        if(active) return START_STICKY;
        String target=intent==null?null:intent.getStringExtra("selectedEpoch");
        if(target!=null && !target.equals(Vault.fileEpoch(this))) {stopSelf(id);return START_NOT_STICKY;}
        inboundOnly=receiveOnly(this);
        try { startForeground(NOTIFY,card()); }
        catch(RuntimeException e) { toast("无法启动常驻通知，请检查系统设置"); stopSelf(); return START_NOT_STICKY; }
        peer=Vault.load(this);
        fileEpoch=Vault.fileEpoch(this);
        if(peer==null || !Preferences.get(this,Preferences.RUN) || !notificationsOK(this) || writer.isShutdown()) {
            toast("请检查配对信息和通知权限"); stopForeground(STOP_FOREGROUND_REMOVE); stopSelf(); return START_NOT_STICKY;
        }
        active=true; transfers=new Transfers(this,ui); instance=this; changed();
        network=new Thread(this::run,"ClipBridge");
        network.start();
        writer.scheduleWithFixedDelay(()->{
            if(active && !notificationsOK(this)) {
                ui.post(()->{ if(active && !notificationsOK(this)) stop(); });
                return;
            }
            SSLSocket sock=live;
            if(active && sock!=null) transmit(sock,"ping",null,false);
        },19,19,TimeUnit.SECONDS);
        return START_STICKY;
    }
    @Override public IBinder onBind(Intent i) { return null; }
    @Override public void onDestroy() {
        shutdown();
        if(closing==this)closing=null;
        Runnable next=restart;restart=null;
        super.onDestroy();
        if(next!=null)ui.post(next);
    }
    void stop() { closing=this; Preferences.set(this,Preferences.RUN,false); shutdown(); stopForeground(STOP_FOREGROUND_REMOVE); stopSelf(); }
    private void shutdown() {
        if(instance==this) instance=null;
        active=false;
        AudioPlaybackService.stopWith(this,null);
        if(transfers!=null) transfers.close();
        fallback=null;
        ui.removeCallbacksAndMessages(null);
        if(network!=null) network.interrupt();
        deviceCode="";
        SSLSocket dial=opening;opening=null;
        if(dial!=null)new Thread(()->close(dial),"CloseDial").start();
        SSLSocket s=live; live=null;
        if(s!=null) new Thread(()->close(s),"Close").start();
        writer.shutdownNow(); changed();
    }
    private static void close(Socket s) { try { if(s!=null) s.close(); } catch(IOException ignored) {} }
    private void attach(SSLSocket sock) {
        if(!active || live!=sock) return;
        clearPending();
        deviceCode="";
        status="已连接";
        String seenName=Wire.deviceName(sock);
        try {writer.execute(()->{if(active && session()==sock)Vault.connected(this,peer,fileEpoch,seenName);});}
        catch(RejectedExecutionException ignored){}
        event=inboundOnly?"仅接收电脑文本":"需要时手动发送剪贴板";
        refresh();
    }
    private void run() {
        int delay=1;
        while(active) {
            String problem="等待电脑";
            SSLSocket stream=null;
            try {
                if(fileEpoch.isEmpty() || !fileEpoch.equals(Vault.fileEpoch(this)))break;
                stream=Wire.connect(peer,SettingsActivity.localName(this),new FileIdentity(fileEpoch),
                    new PeerIdentity(peer),pin->ui.post(()->{
                       if(active && live==null && opening!=null) {
                           deviceCode=FileIdentity.display(pin);
                           status="等待电脑核对";
                           event="设备核对码  "+deviceCode+" · 一致后请在电脑确认";
                           refresh();
                       }
                    }),dial->{opening=dial;if(!active)close(dial);});
                opening=null;
                if(!active || !fileEpoch.equals(Vault.fileEpoch(this)))break;
                final SSLSocket sock=stream;
                sessionEpoch=java.util.UUID.randomUUID().toString();
                live=sock;
                if(!active) break;
                delay=1;
                ui.post(()->attach(sock));
                Wire.Reader in=new Wire.Reader(sock.getInputStream());
                while(active && live==sock) {
                    JSONObject obj=in.next();
                    String t=obj.optString("t");
                    if("ping".equals(t)) fileControl(sock,new JSONObject().put("t","pong"));
                    else if(AudioControl.replyType(t) && Wire.audioAuto(sock)) AudioPlaybackService.reply(this,sock,obj);
                    else if(t.startsWith("file_")) transfers.frame(sock,obj,t);
                    else if("clip".equals(t) && obj.opt("text") instanceof String) {
                        String s=obj.getString("text");
                        if(Wire.allowed(s)) ui.post(()->{
                            if(active && live==sock) receive(s,false);
                        });
                    }
                }
            } catch(SSLHandshakeException | Wire.Refused e) {
                problem="请核对配对信息"; delay=30;
            } catch(Exception ignored) {
                // No logs: frames, tokens or user content must not be persisted.
            } finally {
                opening=null;
                live=null; close(stream);
                if(stream!=null) {
                    transfers.lost(stream);
                    final SSLSocket lost=stream;
                    ui.post(()->AudioPlaybackService.stopWith(this,lost));
                }
            }
            if(!active) break;
            final String state=problem;
            ui.post(()->{
                if(active && live==null) {
                    deviceCode=""; clearPending(); status=state; event="已断开 · 自动重连中"; refresh();
                }
            });
            try { Thread.sleep(delay*1000L); } catch(InterruptedException e) { break; }
            delay=Math.min(delay*2,30);
        }
    }
    private void transmit(SSLSocket sock,String t,String text,boolean manual) {
        try {
            if(!active || live!=sock || (text!=null && (inboundOnly || locked()))) return;
            JSONObject msg=new JSONObject().put("t",t);
            if(text!=null) {
                msg.put("text",text);
                if(msg.toString().getBytes(StandardCharsets.UTF_8).length>Wire.FRAME_LIMIT) {
                    ui.post(()->notice("转义后文本过长",manual)); return;
                }
            }
            if(!fileWrite(sock,msg)) throw new IOException();
            if(text!=null) {
                HistoryStore.get(this).log(text);
                ui.post(()->{ if(live==sock && active) notice("已发往电脑",manual); });
            }
        } catch(Exception e) {
            close(sock);
            if(manual) ui.post(()->notice("发送失败，请重试",true));
        } finally { if(text!=null) writing.set(false); }
    }
    private void toast(String msg) { Toast.makeText(this,msg,Toast.LENGTH_SHORT).show(); }
    private void notice(String msg,boolean manual) {
        event=msg; changed(); if(manual) toast(msg);
    }
    private static boolean marked(ClipDescription d) {
        PersistableBundle b=d.getExtras();
        return b!=null && (b.getBoolean("android.content.extra.IS_SENSITIVE",false) || b.getBoolean("app.clipbridge.received",false));
    }
    void readAndSendFromMainWindow(MainActivity window) {
        readAndSendFromWindow(window,session());
    }
    void readAndSendFromQuickWindow(QuickSendActivity window) {
        SSLSocket sock=session();
        if(sock==null || quickSession(window.getIntent()).isEmpty() || sock!=session()) {
            toast("连接已变更，请从当前通知重试"); return;
        }
        readAndSendFromWindow(window,sock);
    }
    private void readAndSendFromWindow(Activity window,SSLSocket sock) {
        if(inboundOnly) { toast("当前仅接收电脑文本"); return; }
        if(sock==null || session()!=sock || locked() || !window.hasWindowFocus() || window.isFinishing()) {
            toast("请解锁并在剪桥前台重试"); return;
        }
        try {
            ClipData clip=clipboard.getPrimaryClip();
            if(clip==null || clip.getItemCount()!=1 || clip.getItemAt(0).getText()==null) {
                toast("仅支持一段纯文本"); return;
            }
            if(marked(clip.getDescription())) { toast("敏感内容或来自电脑的文本不会回传"); return; }
            sendText(clip.getItemAt(0).getText().toString(),true,sock);
        } catch(RuntimeException e) { toast("当前无法读取剪贴板，请使用系统分享"); }
    }
    void sendText(String s,boolean manual) { sendText(s,manual,session()); }
    private void sendText(String s,boolean manual,SSLSocket sock) {
        if(inboundOnly) { if(manual) toast("当前仅接收电脑文本"); return; }
        if(sock==null || session()!=sock || locked()) { if(manual) toast("请先解锁并连接电脑"); return; }
        if(!Wire.allowed(s)) { notice("仅限 64 KiB 内文本，不发送配对串",manual); return; }
        if(!writing.compareAndSet(false,true)) { notice("上一条还没发完，请重试",manual); return; }
        clearPending(); refresh();
        try { writer.execute(()->transmit(sock,"clip",s,manual)); }
        catch(RejectedExecutionException e) {
            writing.set(false);
            notice("连接已断开，请重新连接",manual);
        }
    }
    private void clearPending() {
        fallback=null; ui.removeCallbacks(expire);
    }
    private void receive(String s,boolean manual) {
        clearPending();
        if(locked()) { notice("锁屏时已跳过接收",manual); return; }
        // Android 10+ can silently discard a background write on some
        // devices. Offer a single short-lived foreground retry without
        // reading the clipboard to check what was stored.
        boolean reapply=Build.VERSION.SDK_INT>=29 && !manual;
        try {
            ClipData data=ClipData.newPlainText("剪桥",s);
            PersistableBundle extras=new PersistableBundle();
            extras.putBoolean("app.clipbridge.received",true);
            extras.putBoolean("android.content.extra.IS_SENSITIVE",true);
            data.getDescription().setExtras(extras);
            clipboard.setPrimaryClip(data);
            if(!manual) HistoryStore.get(this).log(s);
            notice("已收到电脑文本",manual);
        } catch(RuntimeException e) {
            reapply=true; notice("系统限制写入，请在前台重试",manual);
        }
        // Some ROMs silently discard background writes. Keep only this one item, briefly.
        if(reapply) { fallback=s; ui.postDelayed(expire,60000); }
        refresh();
    }
    void reapply() { if(fallback!=null) receive(fallback,true); }
}
