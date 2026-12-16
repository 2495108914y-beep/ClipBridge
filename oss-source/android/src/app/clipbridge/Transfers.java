package app.clipbridge;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.*;
import android.database.Cursor;
import android.net.Uri;
import android.os.Handler;
import android.os.SystemClock;
import android.provider.OpenableColumns;
import android.provider.DocumentsContract;
import android.os.ParcelFileDescriptor;
import java.io.*;
import java.security.SecureRandom;
import java.security.MessageDigest;
import java.util.concurrent.*;
import javax.net.ssl.SSLSocket;
import org.json.*;

/** One transfer per direction. The system picker supplies URIs, never a peer-supplied path. */
final class Transfers {
    static final int FILE_NOTICE=22;
    private static final String NOTICE_CHANNEL="file_offer", TEMP_PREFIX="cb-incoming-";
    private static final SecureRandom RNG=new SecureRandom();
    private static final long SPARE=32L<<20;
    private static final long OFFER_TIMEOUT=90_000L, IDLE_TIMEOUT=60_000L;
    private static boolean scrubbed; // first service startup in each process
    private final SyncService owner;
    private final Handler ui;
    private final ExecutorService filesOut=worker("FileSend"),filesIn=worker("FileSave");
    private final Runnable tick=this::tick;
    private final NotificationManager notifications;
    private volatile Incoming incoming;
    private volatile Outgoing outgoing;
    private volatile boolean closed;
    private volatile Preparation preparing;
    private volatile FileProgress lastSend,lastReceive;
    private long lastNotice; // main thread; no progress-related notification storms
    private static final long RESULT_MS=7000L;
    private static final class Preparation {
        final SSLSocket socket;
        final Object token=new Object();
        Preparation(SSLSocket s) { socket=s; }
    }
    private static ExecutorService worker(String name) {
        return new ThreadPoolExecutor(1,1,0L,TimeUnit.SECONDS,new ArrayBlockingQueue<>(4),r->new Thread(r,name));
    }
    private static class Flow {
        final SSLSocket socket;
        final FileWire.Offer offer;
        final long offeredAt=SystemClock.elapsedRealtime();
        volatile long progressedAt=offeredAt;
        final boolean v2, large;
        final Object token=new Object();
        volatile long bytes,copied; // verified staging -> provider copy is a distinct step
        long lastRefresh;
        volatile int phase=0; // -1 preparing, 0 offer, 1 streams, 2 saves, 3 final sync (receive)
        Flow(SSLSocket s,FileWire.Offer o) {
            socket=s; offer=o; v2=Wire.fileV2(s); large=Wire.fileLarge(s);
        }
        boolean match(SSLSocket s,String id) { return socket==s && offer.id.equals(id); }
    }
    private static final class Incoming extends Flow {
        final String ticket=java.util.UUID.randomUUID().toString();
        volatile AutoReceive.Grant grant;
        volatile Uri dest;
        boolean appCreated;
        String verifiedHash;
        File part;
        OutputStream data;
        FileWire.Receiver receiver;
        Incoming(SSLSocket s,FileWire.Offer o) { super(s,o); }
        void stage(File directory) throws IOException {
            if(data!=null) return;
            part=File.createTempFile(TEMP_PREFIX,".part",directory);
            data=new BufferedOutputStream(new FileOutputStream(part),FileWire.CHUNK);
            receiver=new FileWire.Receiver(offer.size,data,Wire.fileLimit(socket));
        }
        synchronized void clear() {
            if(data!=null) try { data.close(); } catch(IOException ignored) {}
            data=null;
            if(part!=null) part.delete();
            part=null; receiver=null;
        }
    }
    private static final class Outgoing extends Flow {
        final Uri source;
        boolean endWritten,receipt; // synchronized on Transfers
        Outgoing(SSLSocket s,FileWire.Offer o,Uri uri) { super(s,o); source=uri; }
    }
    Transfers(SyncService s,Handler handler) {
        owner=s; ui=handler;
        notifications=s.getSystemService(NotificationManager.class);
        notifications.createNotificationChannel(new NotificationChannel(NOTICE_CHANNEL,"文件接收请求",NotificationManager.IMPORTANCE_DEFAULT));
        if(!scrubbed) try {
            scrubbed=true;
            filesIn.execute(()->{
            File[] stale=owner.getCacheDir().listFiles((d,n)->n.startsWith(TEMP_PREFIX) && n.endsWith(".part"));
            if(stale!=null) for(File p:stale) p.delete();
        }); } catch(RejectedExecutionException ignored){}
        ui.postDelayed(tick,5000);
    }
    private void progress(Flow flow,long done) {
        if(flow instanceof Incoming && flow.phase>=2) flow.copied=done;
        else flow.bytes=done;
        long now=SystemClock.elapsedRealtime();
        flow.progressedAt=now;
        if(now-flow.lastRefresh>=250L) {
            flow.lastRefresh=now;
            ui.post(()->{
                if(closed || (incoming!=flow && outgoing!=flow) || flow.socket!=owner.session()) return;
                long tick=SystemClock.elapsedRealtime();
                if(tick-lastNotice>=1200L) { lastNotice=tick; owner.fileProgress(); }
                else SyncService.changed();
            });
        }
    }
    private void report(String msg) {
        ui.post(()->{ if(!closed) { notifyOffer(); owner.fileStatus(msg); } });
    }
    FileWire.Offer pending() { Incoming f=incoming; return f==null || f.phase!=0 ? null:f.offer; }
    boolean working() {
        Incoming f=incoming;
        return preparing!=null || outgoing!=null || f!=null && f.phase!=0;
    }
    boolean sending() { return preparing!=null || outgoing!=null; }
    synchronized FileProgress meter(boolean rx) {
        if(closed) return null;
        SSLSocket socket=owner.session();
        if(socket==null) return null;
        if(!rx && preparing!=null && preparing.socket==socket)
            return new FileProgress(false,preparing.token,"",-1,0,0,FileProgress.PREPARE,"读取文件信息");
        Flow f=rx?incoming:outgoing;
        if(f==null) return rx?lastReceive:lastSend;
        if(f.socket!=socket) return null;
        int stage=f.phase;
        // The existing review card owns a pending incoming offer, never a second cancel control.
        if(rx && stage==FileProgress.WAIT) return null;
        String status=stage==FileProgress.PREPARE?"检查可用空间":
            stage==FileProgress.WAIT?"等待对方接受":
            stage==FileProgress.STREAM?(rx?"接收中":"发送中"):
            stage==FileProgress.FLUSH?"正在提交文件":(rx?"保存到本机":"等待对方保存");
        return new FileProgress(rx,f.token,f.offer.name,f.offer.size,f.bytes,f.copied,stage,status);
    }
    // Never put names, paths, peer identifiers or content in a notification.
    void decorate(Notification.Builder card) {
        FileProgress tx=meter(false), rx=meter(true);
        if(tx!=null && !tx.active()) tx=null;
        if(rx!=null && !rx.active()) rx=null;
        if(tx==null && rx==null) return;
        if(pending()!=null) return;
        if(tx!=null && rx!=null) {
            card.setContentText(tx.compact()+" · "+rx.compact());
            return; // The OS has a single track. Don't misrepresent two flows as one.
        }
        FileProgress p=tx!=null?tx:rx;
        card.setContentText(p.compact()).setProgress(100,p.percent,p.busy());
    }
    // Must hold this monitor. Keep a brief, nameless receipt, never across sessions.
    private void result(Flow f,boolean rx,String message,boolean success) {
        if(closed || owner.session()!=f.socket) return;
        FileProgress p=new FileProgress(rx,null,"",f.offer.size,f.bytes,f.copied,
            success?FileProgress.DONE:FileProgress.ERROR,message);
        if(rx) lastReceive=p; else lastSend=p;
        ui.postDelayed(()->{
            synchronized(Transfers.this) {
                if(closed || (rx?lastReceive:lastSend)!=p) return;
                if(rx) lastReceive=null; else lastSend=null;
            }
            SyncService.changed();
        },RESULT_MS);
    }
    String connectedTo() { return owner.sessionId(); }
    long limit() { return Wire.fileLimit(owner.session()); }
    private String overLimit(SSLSocket s) {
        if(Wire.fileLimit(s)==FileWire.LEGACY_MAX_SIZE) return "当前对端仅支持 128 MiB，请升级电脑端";
        return "当前连接单文件上限 2 GiB；更大文件需两端新版并使用原生局域网";
    }
    void picked(Uri uri,String sessionId) {
        SSLSocket s=owner.session();
        if(closed || s==null || !connectedTo().equals(sessionId) || uri==null || !"content".equals(uri.getScheme()) || sending()) {
            report("连接已变更或正在传输，请重新选择文件"); return;
        }
        final Preparation task=new Preparation(s);
        lastSend=null; preparing=task;
        report("正在读取所选文件信息");
        try {
            filesOut.execute(()->{
                try {
                    String name=null; long size=-1;
                    try(Cursor c=owner.getContentResolver().query(uri,new String[]{OpenableColumns.DISPLAY_NAME,OpenableColumns.SIZE},null,null,null)) {
                        if(c!=null && c.moveToFirst()) {
                            int ni=c.getColumnIndex(OpenableColumns.DISPLAY_NAME),si=c.getColumnIndex(OpenableColumns.SIZE);
                            if(ni>=0) name=c.getString(ni);
                            if(si>=0 && !c.isNull(si)) size=c.getLong(si);
                        }
                    }
                    if(size<0) try(ParcelFileDescriptor fd=owner.getContentResolver().openFileDescriptor(uri,"r")) {
                        if(fd!=null) size=fd.getStatSize();
                    }
                    byte[] rand=new byte[16]; RNG.nextBytes(rand);
                    final FileWire.Offer offer=new FileWire.Offer(Wire.hex(rand),name,size,FileWire.LAN_LIMIT);
                    ui.post(()->{
                        if(closed || owner.session()!=s || preparing!=task) return;
                        preparing=null;
                        if(!FileWire.sizeAllowed(offer.size,Wire.fileLimit(s))) {
                            report(overLimit(s)); return;
                        }
                        Outgoing file=new Outgoing(s,offer,uri); outgoing=file;
                        try { owner.fileControl(s,offer.message()); report("等待电脑接受文件"); }
                        catch(JSONException e) { finishOut(file,"文件信息不受支持",false); }
                    });
                } catch(Exception e) {
                    ui.post(()->{
                        if(preparing==task) { preparing=null; report("无法发送：需要可读取的文件名和可知大小"); }
                    });
                }
            });
        } catch(RejectedExecutionException e) { preparing=null; report("正在清理上一次传输，请重试"); }
    }
    // Do not reuse picker consent after a reconnect or a re-offer with the same remote ID.
    String ticket(FileWire.Offer offer) {
        Incoming f=incoming;
        return f!=null && f.offer==offer && f.phase==0 && current(f)?f.ticket:"";
    }
    void accept(String ticket,Uri dest) { accept(ticket,dest,false); }
    void accept(String ticket,Uri dest,boolean appCreated) {
        if(dest==null || !"content".equals(dest.getScheme())) { reject(ticket); return; }
        Incoming f;
        synchronized(this) {
            f=incoming;
            if(closed || f==null || !f.ticket.equals(ticket) || f.phase!=0 || f.socket!=owner.session()
               || SystemClock.elapsedRealtime()-f.offeredAt>OFFER_TIMEOUT) {
                if(appCreated && (f==null || !dest.equals(f.dest))) discard(dest);
                report(appCreated?"请求已失效":"请求已失效；若系统已创建空文件，可手动删除"); return;
            }
            f.dest=dest; f.appCreated=appCreated;
            f.progressedAt=SystemClock.elapsedRealtime(); f.phase=-1;
        }
        report("正在检查保存空间");
        try { filesIn.execute(()->prepare(f)); }
        catch(RejectedExecutionException e) { finishIn(f,"文件存储繁忙，请稍后重试","file_reject"); }
    }
    // Only discard documents created by FolderSaver for this exact request.
    // A URI handed back from Save As is never deleted on the user's behalf.
    private void discard(Uri dest) {
        try { filesIn.execute(()->FolderSaver.discardCreated(owner,dest)); }
        catch(RejectedExecutionException ignored) { report("请检查目标目录是否遗留空文件"); }
    }
    private static boolean onPrimaryStorage(Uri dest) {
        if("com.android.providers.downloads.documents".equals(dest.getAuthority())) return true;
        if(!"com.android.externalstorage.documents".equals(dest.getAuthority())) return false;
        try { return DocumentsContract.getDocumentId(dest).startsWith("primary:"); }
        catch(RuntimeException ignored) { return false; }
    }
    private void autoOrManual(Incoming f) {
        if(!current(f)) return;
        AutoReceive.Grant grant=f.grant;
        if(grant!=null && grant.valid(owner,f.socket) && FolderSaver.supportsCreate(owner,grant.tree)) {
            prepare(f);
            return;
        }
        synchronized(this) {
            if(!current(f))return;
            f.grant=null;f.phase=0;
        }
        report("请手动确认文件和保存位置");
    }
    private void prepare(Incoming f) {
        if(!current(f)) return;
        try {
            File cache=owner.getCacheDir();
            // App cache first, then a second copy for a primary/shared-storage
            // destination. Other SAF providers cannot reliably report free bytes.
            int copies=f.grant!=null || onPrimaryStorage(f.dest)?2:1;
            if(!FileWire.hasSpace(f.offer.size,cache.getUsableSpace(),copies,SPARE)) {
                finishIn(f,"手机存储空间不足；本机接收请预留两倍文件大小和 32 MiB","file_reject"); return;
            }
            synchronized(f) {
                if(!current(f)) return;
                f.stage(cache);
            }
            synchronized(this) {
                if(!current(f)) return;
                if(f.grant!=null && !f.grant.valid(owner,f.socket)) {
                    finishIn(f,"自动接收授权已失效，未接收","file_reject"); return;
                }
                if(SystemClock.elapsedRealtime()-f.offeredAt<=OFFER_TIMEOUT) {
                    f.progressedAt=SystemClock.elapsedRealtime(); f.phase=1;
                    report("正在接收文件"); signal(f,"file_accept"); return;
                }
            }
            finishIn(f,"文件请求已过期","file_reject");
        } catch(Exception e) { finishIn(f,"无法建立临时文件，请检查手机空间","file_reject"); }
    }
    void reject(String ticket) {
        Incoming f=incoming;
        if(f!=null && f.phase==0 && f.ticket.equals(ticket)) finishIn(f,"已拒绝文件","file_reject");
    }
    void revokeIfChanged() {
        Incoming f=incoming;
        AutoReceive.Grant grant=f==null?null:f.grant;
        if(grant==null || grant.valid(owner,f.socket)) return;
        synchronized(this) {
            if(current(f) && f.grant==grant && f.phase<3)
                finishIn(f,"自动接收权限已变更，已停止",f.phase<=0?"file_reject":"file_cancel");
        }
    }
    synchronized void cancel(FileProgress p) {
        if(closed || p==null || p.token==null) return;
        if(!p.receiving) {
            Preparation task=preparing;
            if(task!=null && task.token==p.token && task.socket==owner.session()) {
                preparing=null; report("已取消发送"); return;
            }
            Outgoing o=outgoing;
            if(o!=null && o.token==p.token && current(o)) finishOut(o,"已取消发送",true);
        } else {
            Incoming f=incoming;
            if(f!=null && f.token==p.token && current(f) && f.phase!=0 && f.phase<3)
                finishIn(f,f.dest==null || f.appCreated?"已取消接收":"已取消接收；请检查是否遗留空文件",f.phase<1?"file_reject":"file_cancel");
        }
    }
    void frame(SSLSocket sock,JSONObject packet,String t) {
        if(closed || sock!=owner.session() || !(packet.opt("id") instanceof String)) return;
        String id=packet.optString("id");
        if(!FileWire.validId(id)) return;
        Incoming f=incoming;
        Outgoing o=outgoing;
        switch(t) {
            case "file_offer":
                try {
                    FileWire.Offer offer=FileWire.Offer.parse(packet,FileWire.LAN_LIMIT);
                    if(!FileWire.sizeAllowed(offer.size,Wire.fileLimit(sock))) {
                        send(sock,"file_reject",id); report(overLimit(sock)); return;
                    }
                    if(f!=null || (o!=null && o.offer.id.equals(id))) {
                        if(f==null || !f.offer.id.equals(id)) send(sock,"file_reject",id);
                        return;
                    }
                    Incoming next=new Incoming(sock,offer);
                    next.grant=AutoReceive.offer(owner,sock);
                    if(next.grant!=null) next.phase=-1;
                    synchronized(this) {
                        if(closed || sock!=owner.session()) return;
                        lastReceive=null; incoming=next;
                    }
                    if(next.grant==null) report("收到文件请求");
                    else try {
                        report("正在检查自动接收目录");
                        filesIn.execute(()->autoOrManual(next));
                    } catch(RejectedExecutionException busy) {
                        finishIn(next,"文件存储繁忙，请稍后重试","file_reject");
                    }
                } catch(Exception e) { send(sock,"file_reject",id); }
                break;
            case "file_accept":
                if(o!=null && o.match(sock,id) && o.phase==0) {
                    if(SystemClock.elapsedRealtime()-o.offeredAt>OFFER_TIMEOUT) {
                        finishOut(o,"文件请求已过期",true); return;
                    }
                    o.phase=1; o.progressedAt=SystemClock.elapsedRealtime();
                    try { filesOut.execute(()->stream(o)); report("正在发送文件"); }
                    catch(RejectedExecutionException e) { finishOut(o,"正在清理上一次传输，请重试",true); }
                }
                break;
            case "file_reject":
                if(o!=null && o.match(sock,id) && o.phase==0) finishOut(o,"电脑未接受文件",false);
                break;
            case "file_done":
                if(o!=null && o.match(sock,id)) confirmSent(o,false);
                break;
            case "file_cancel":
                if(o!=null && o.match(sock,id)) finishOut(o,"电脑取消了文件传输",false);
                if(f!=null && f.match(sock,id)) finishIn(f,"电脑取消了文件传输",null);
                break;
            case "file_chunk":
                if(f!=null && f.match(sock,id) && f.phase==1) {
                    try {
                        synchronized(f) {
                            if(incoming!=f) return;
                            byte[] bytes=FileWire.decode(packet);
                            f.receiver.add(bytes);
                            progress(f,f.offer.size-f.receiver.remaining());
                        }
                    } catch(Exception e) { finishIn(f,"文件无效或设备空间不足","file_cancel"); }
                }
                break;
            case "file_end":
                if(f!=null && f.match(sock,id) && f.phase==1) {
                    try {
                        synchronized(f) {
                            if(incoming!=f) return;
                            if(f.v2) {
                                f.verifiedHash=(String)packet.opt("sha256");
                                f.receiver.finish(f.verifiedHash);
                            } else f.receiver.finish();
                            f.data.close(); f.data=null;
                            f.phase=2; f.progressedAt=SystemClock.elapsedRealtime();
                        }
                        report("正在保存文件"); filesIn.execute(()->save(f));
                    } catch(Exception e) { finishIn(f,"文件不完整或校验失败，未保存","file_cancel"); }
                }
                break;
        }
    }
    private void stream(Outgoing o) {
        try(InputStream in=owner.getContentResolver().openInputStream(o.source)) {
            if(in==null) throw new IOException();
            byte[] b=new byte[FileWire.CHUNK];
            MessageDigest digest=FileWire.digest();
            long remaining=o.offer.size;
            while(remaining>0) {
                if(!current(o)) return;
                int n=in.read(b,0,(int)Math.min(remaining,b.length));
                if(n<=0 || n>remaining) throw new EOFException();
                if(!current(o)) return;
                if(!owner.fileWrite(o.socket,FileWire.chunk(o.offer.id,b,n))) throw new IOException();
                if(o.v2) digest.update(b,0,n);
                remaining-=n; progress(o,o.offer.size-remaining);
            }
            if(in.read()!=-1) throw new IOException();
            if(!current(o)) return;
            o.phase=2; o.progressedAt=SystemClock.elapsedRealtime();
            report("等待电脑保存文件");
            JSONObject end=FileWire.signal("file_end",o.offer.id);
            if(o.v2) end.put("sha256",FileWire.digestHex(digest));
            if(!owner.fileWrite(o.socket,end)) throw new IOException();
            confirmSent(o,true);
        } catch(Exception e) { finishOut(o,"文件发送失败或文件已变更",true); }
    }
    private synchronized void confirmSent(Outgoing o, boolean write) {
        if(!current(o) || o.phase!=2 || o.bytes!=o.offer.size) return;
        if(write) o.endWritten=true; else o.receipt=true;
        // The reader can observe a valid receipt before the sending thread resumes.
        if(o.endWritten && o.receipt) finishOut(o,"电脑已保存文件",false,true);
    }
    private void save(Incoming f) {
        File saved;
        synchronized(f) { if(!current(f)) return; saved=f.part; }
        try {
            if(saved==null || saved.length()!=f.offer.size || !current(f)) throw new IOException();
            if(f.grant!=null) {
                // Do not create even an empty destination until integrity validation.
                if(!f.v2 || !f.grant.valid(owner,f.socket) ||
                   !FileWire.hasSpace(f.offer.size,owner.getCacheDir().getUsableSpace(),1,SPARE)) throw new IOException();
                Uri doc=FolderSaver.openUnique(owner,f.grant.tree,f.offer.name);
                boolean use=false;
                synchronized(this) {
                    if(current(f) && f.grant.valid(owner,f.socket)) {
                        f.dest=doc; f.appCreated=true; use=true;
                    }
                }
                if(!use) { FolderSaver.discardCreated(owner,doc); throw new IOException(); }
            }
            MessageDigest digest=FileWire.digest();
            try(InputStream in=new FileInputStream(saved); OutputStream out=owner.getContentResolver().openOutputStream(f.dest,"wt")) {
                if(out==null) throw new IOException();
                byte[] b=new byte[FileWire.CHUNK]; long length=0;
                int n;
                while((n=in.read(b))!=-1) {
                    if(!current(f)) return;
                    if(n==0 || n>f.offer.size-length) throw new IOException();
                    if(f.v2) digest.update(b,0,n);
                    out.write(b,0,n); length+=n; progress(f,length);
                }
                if(length!=f.offer.size || (f.v2 && !FileWire.digestHex(digest).equals(f.verifiedHash))) throw new IOException();
                synchronized(this) {
                    if(!current(f)) return;
                    f.phase=3;
                }
                report("正在提交文件");
                out.flush();
            }
            if(current(f)) finishIn(f,f.grant==null?"文件已保存":"文件已自动保存到默认目录","file_done");
        } catch(Exception e) { finishIn(f,"保存失败，请检查目标位置、空间及不完整文件","file_cancel"); }
    }
    private boolean current(Outgoing f) { return !closed && f==outgoing && f.socket==owner.session(); }
    private boolean current(Incoming f) { return !closed && f==incoming && f.socket==owner.session(); }
    private void send(SSLSocket s,String type,String id) {
        try { owner.fileControl(s,FileWire.signal(type,id)); } catch(JSONException ignored) {}
    }
    private void signal(Flow f,String type) { send(f.socket,type,f.offer.id); }
    private void finishOut(Outgoing f,String message,boolean cancel) {
        finishOut(f,message,cancel,false);
    }
    private void finishOut(Outgoing f,String message,boolean cancel,boolean confirmed) {
        synchronized(this) {
            if(outgoing!=f) return;
            outgoing=null;
            result(f,false,message,confirmed);
        }
        if(cancel) signal(f,"file_cancel");
        report(message);
    }
    private void finishIn(Incoming f,String message,String signal) {
        synchronized(this) {
            if(incoming!=f) return;
            incoming=null;
            result(f,true,message,"file_done".equals(signal));
        }
        clean(f,!"file_done".equals(signal));
        if(f.grant!=null && "file_done".equals(signal)) {
            ui.post(()->{
                if(closed)return;
                try {
                    Notification notice=new Notification.Builder(owner,NOTICE_CHANNEL).setSmallIcon(R.drawable.ic_notify)
                        .setContentTitle("剪桥 · 自动接收完成").setContentText("已保存到默认接收目录，未自动打开。")
                        .setVisibility(Notification.VISIBILITY_SECRET).setOnlyAlertOnce(true).setAutoCancel(true).build();
                    notifications.notify("automatic-file-saved",FILE_NOTICE,notice);
                } catch(RuntimeException ignored) {}
            });
        }
        if(signal!=null) signal(f,signal);
        report(message);
    }
    private void clean(Incoming f,boolean incomplete) {
        Runnable action=()->{
            f.clear();
            if(incomplete && f.appCreated && f.dest!=null) FolderSaver.discardCreated(owner,f.dest);
        };
        try { filesIn.execute(action); }
        catch(RejectedExecutionException busy) {
            // Never leak the local temp descriptor if a provider is stalled.
            f.clear();
            if(incomplete && f.appCreated) report("请检查默认目录是否遗留未完成文件");
        }
    }
    void lost(SSLSocket s) {
        synchronized(this) { lastSend=null;lastReceive=null; }
        Preparation task=preparing; if(task!=null && task.socket==s) preparing=null;
        Incoming f=incoming; Outgoing o=outgoing;
        if(f!=null && f.socket==s) finishIn(f,f.dest==null || f.appCreated?
            "连接中断，文件未完整保存":"连接中断；请检查目标目录是否遗留空文件或不完整文件",null);
        if(o!=null && o.socket==s) finishOut(o,"连接中断，发送已取消",false);
    }
    private void tick() {
        if(closed) return;
        long now=SystemClock.elapsedRealtime();
        Incoming f=incoming; Outgoing o=outgoing;
        if(f!=null && !(f.large && f.phase==3) &&
           now-(f.phase<=0?f.offeredAt:f.progressedAt)>(f.phase<=0?OFFER_TIMEOUT:IDLE_TIMEOUT))
            finishIn(f,"接收文件超时",f.phase<=0?"file_reject":"file_cancel");
        // A successful LAN transfer of a very large file may now wait
        // for the destination filesystem to flush for over a minute.
        // The authenticated socket heartbeat and explicit cancel remain.
        if(o!=null && !(o.large && o.phase==2) &&
           now-(o.phase==0?o.offeredAt:o.progressedAt)>(o.phase==0?OFFER_TIMEOUT:IDLE_TIMEOUT))
            finishOut(o,"发送文件超时",true);
        ui.postDelayed(tick,5000);
    }
    private void notifyOffer() {
        if(closed || pending()==null) { notifications.cancel(FILE_NOTICE); return; }
        PendingIntent open=PendingIntent.getActivity(owner,31,new Intent(owner,MainActivity.class)
            .setAction(SyncService.OPEN_FILE).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP|Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_UPDATE_CURRENT|PendingIntent.FLAG_IMMUTABLE);
        Notification n=new Notification.Builder(owner,NOTICE_CHANNEL).setSmallIcon(R.drawable.ic_notify)
            .setContentTitle("剪桥 · 有文件待确认").setContentText("解锁后打开剪桥，选择保存位置")
            .setVisibility(Notification.VISIBILITY_SECRET).setAutoCancel(true).setOnlyAlertOnce(true)
            .setContentIntent(open).build();
        try { notifications.notify(FILE_NOTICE,n); } catch(RuntimeException ignored) {}
    }
    void close() {
        Incoming f;
        synchronized(this) {
            closed=true; ui.removeCallbacks(tick);
            preparing=null; outgoing=null; lastSend=null; lastReceive=null;
            f=incoming; incoming=null;
        }
        if(f!=null) clean(f,true);
        // Existing saves observe !current on their next chunk. Drain queued
        // cleanup tasks rather than cancelling them on stop or disconnect.
        filesOut.shutdownNow(); filesIn.shutdown();
        notifications.cancel(FILE_NOTICE);
    }
}
