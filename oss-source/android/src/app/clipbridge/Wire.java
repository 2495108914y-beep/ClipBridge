package app.clipbridge;

import java.io.*;
import java.net.*;
import java.nio.ByteBuffer;
import java.nio.charset.*;
import java.security.*;
import java.security.cert.*;
import java.util.*;
import java.util.regex.*;
import javax.net.ssl.*;
import org.json.*;

/** V1: bounded UTF-8 JSON lines. The only trust anchor is the user-confirmed leaf pin. */
public final class Wire {
    private Wire() {}
    public static final int PORT = 45873, AUDIO_PORT=45874, TEXT_LIMIT = 65536, FRAME_LIMIT = 360000;
    public enum Mode { LAN, RELAY, VPN }
    private static final Pattern DIRECT_URI = Pattern.compile(
        "clipbridge://([0-9]{1,3}(?:[.][0-9]{1,3}){3}):45873(/vpn)?[?]fp=([a-fA-F0-9]{64})&key=([a-zA-Z0-9_-]{43})");
    public static final class Peer {
        public final String address, pin, key;
        private final byte[] ip;
        private final RelayPath operator;
        private final Mode profile;
        private Peer(String address,String pin,String key,byte[] ip) { this(address,pin,key,ip,null); }
        private Peer(String address,String pin,String key,byte[] ip,RelayPath operator) {
            this(address,pin,key,ip,operator,operator==null?Mode.LAN:Mode.RELAY);
        }
        private Peer(String address,String pin,String key,byte[] ip,RelayPath operator,Mode mode) {
            this.address=address; this.pin=pin; this.key=key; this.ip=ip; this.operator=operator; this.profile=mode;
        }
        public Mode mode() { return profile; }
        public boolean relay() { return profile==Mode.RELAY; }
        public boolean vpn() { return profile==Mode.VPN; }
        public static Peer parse(String uri) {
            if(uri==null || uri.length()>640) throw new IllegalArgumentException();
            String text=uri.trim();
            Matcher m=DIRECT_URI.matcher(text);
            if(!m.matches()) {
                RelayPath r=RelayPath.parse(text);
                return new Peer(r.host,r.pin,r.key,null,r);
            }
            boolean vpn=m.group(2)!=null;
            String[] octets=m.group(1).split("[.]");
            byte[] ip=new byte[4];
            for(int i=0;i<4;i++) {
                int n=Integer.parseInt(octets[i]);
                if(n>255 || !Integer.toString(n).equals(octets[i])) throw new IllegalArgumentException();
                ip[i]=(byte)n;
            }
            int a=ip[0]&255,b=ip[1]&255;
            boolean privateLAN=a==10 || (a==172 && b>=16 && b<=31) || (a==192 && b==168);
            boolean overlayCGNAT=a==100 && b>=64 && b<=127;
            if(!privateLAN && !(vpn && overlayCGNAT)) throw new IllegalArgumentException();
            return new Peer(m.group(1),m.group(3).toLowerCase(Locale.ROOT),m.group(4),ip,null,vpn?Mode.VPN:Mode.LAN);
        }
        public String uri() {
            return relay()?operator.uri():"clipbridge://"+address+":"+PORT+(vpn()?"/vpn":"")+"?fp="+pin+"&key="+key;
        }
    }

    public static String safeName(String value,String fallback) {
        if(value==null || value.length()>512) return fallback;
        StringBuilder b=new StringBuilder();
        for(int i=0;i<value.length() && b.codePointCount(0,b.length())<48;) {
            int c=value.codePointAt(i);i+=Character.charCount(c);
            if(Character.isISOControl(c) || (c>=0xd800 && c<=0xdfff) || c==0x061c || c==0x200e || c==0x200f
                || (c>=0x202a && c<=0x202e) || (c>=0x2066 && c<=0x2069)) continue;
            b.appendCodePoint(c);
        }
        String text=b.toString().trim();
        return text.isEmpty()?fallback:text;
    }
    public static boolean allowed(String s) {
        if (s==null || s.isEmpty() || s.length()>TEXT_LIMIT || s.indexOf('\0') >= 0) return false;
        if (!StandardCharsets.UTF_8.newEncoder().canEncode(s) ||
            s.getBytes(StandardCharsets.UTF_8).length>TEXT_LIMIT) return false;
        return !s.toLowerCase(Locale.ROOT).contains("clipbridge://");
    }
    public static String hex(byte[] data) {
        final char[] digits="0123456789abcdef".toCharArray();
        StringBuilder b=new StringBuilder(data.length*2);
        for (byte v : data) b.append(digits[(v>>4)&15]).append(digits[v&15]);
        return b.toString();
    }
    public static JSONObject read(InputStream in) throws IOException, JSONException {
        ByteArrayOutputStream buf = new ByteArrayOutputStream(256);
        while (true) {
            int b=in.read();
            if (b<0) throw new EOFException();
            if (b=='\n') break;
            if (buf.size()>=FRAME_LIMIT) throw new IOException("Oversized frame");
            buf.write(b);
        }
        return new JSONObject(StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(buf.toByteArray())).toString());
    }
    /**
     * One bounded reader per authenticated connection. Keep read-ahead for the
     * next frame. Scanning blocks avoids synchronizing twice for every byte of
     * a large Base64 stream. The handshake still uses read() (no read-ahead).
     */
    public static final class Reader {
        private final InputStream stream;
        private final CharsetDecoder decoder=StandardCharsets.UTF_8.newDecoder();
        private byte[] buf=new byte[40960];
        private int start, end;

        public Reader(InputStream in) { stream=in; }
        public JSONObject next() throws IOException,JSONException {
            int scan=start;
            for(;;) {
                while(scan<end) {
                    if(buf[scan]=='\n') {
                        ByteBuffer line=ByteBuffer.wrap(buf,start,scan-start);
                        start=scan+1;
                        return new JSONObject(decoder.decode(line).toString());
                    }
                    scan++;
                }
                if(start!=0) {
                    int remaining=end-start;
                    System.arraycopy(buf,start,buf,0,remaining);
                    end=scan=remaining; start=0;
                }
                if(end>FRAME_LIMIT) throw new IOException("Oversized frame");
                if(end==buf.length) buf=Arrays.copyOf(buf,Math.min(FRAME_LIMIT+1,buf.length*2));
                int n=stream.read(buf,end,buf.length-end);
                if(n<=0) throw new EOFException();
                end+=n;
            }
        }
    }
    // Weak keys scope the negotiated capability to the exact authenticated socket.
    // Effective file version 1/2/3 is pinned for this authenticated socket.
    interface PhoneProof { String sign(String desktopPin,String nonce,JSONObject response) throws Exception; }
    private static final Map<SSLSocket,String> AUDIO_SESSION=Collections.synchronizedMap(new WeakHashMap<>());
    static Peer audioPeer(SSLSocket socket,Peer target) {
        if(socket==null || target==null)return null;
        String ephemeral=AUDIO_SESSION.get(socket);
        return ephemeral==null?target:new Peer(target.address,target.pin,ephemeral,target.ip,target.operator,target.profile);
    }
    private static final Map<SSLSocket,String> FILE_PROOFS=Collections.synchronizedMap(new WeakHashMap<>());
    static String filePhonePin(SSLSocket socket) { return socket==null?null:FILE_PROOFS.get(socket); }
    private static final Map<SSLSocket,Integer> FILE_CAPS=Collections.synchronizedMap(new WeakHashMap<>());
    private static final Map<SSLSocket,String> DEVICE_NAMES=Collections.synchronizedMap(new WeakHashMap<>());
    static String deviceName(SSLSocket s) { return s==null?"Windows 电脑":safeName(DEVICE_NAMES.get(s),"Windows 电脑"); }
    private static int fileVersion(SSLSocket s) {
        Integer version=s==null?null:FILE_CAPS.get(s);
        return version==null?1:version;
    }
    public static boolean fileV2(SSLSocket s) { return fileVersion(s)>=2; }
    public static boolean fileLarge(SSLSocket s) { return fileVersion(s)==3; }
    public static long fileLimit(SSLSocket s) { return limitForVersion(fileVersion(s)); }
    static long limitForVersion(int version) {
        // These V1/V2 wire limits are fixed across releases. Keep Wire usable
        // in standalone clipboard-only diagnostics without the file codec.
        return version==3?Long.MAX_VALUE:version==2?2L<<30:128L<<20;
    }
    private static boolean integer(Object val,int expected) {
        return Integer.valueOf(expected).equals(val)||Long.valueOf(expected).equals(val);
    }
    // Keep fileV:2 in the greeting for older digest-capable peers. Apply the
    // wider limit ONLY if the authenticated LAN-session peer echoed fileLarge.
    static int negotiatedFiles(Mode profile,JSONObject ack) {
        if(!"ok".equals(ack.optString("t")) || !integer(ack.opt("fileV"),2)) return 1;
        return profile==Mode.LAN && integer(ack.opt("fileLarge"),1)?3:2;
    }
    private static final Map<SSLSocket,Boolean> AUDIO_READY=Collections.synchronizedMap(new WeakHashMap<>());
    private static final Map<SSLSocket,Boolean> AUDIO_AUTO=Collections.synchronizedMap(new WeakHashMap<>());
    public static boolean audioAuto(SSLSocket s) { return s!=null && AUDIO_AUTO.containsKey(s); }
    public static boolean audioReady(SSLSocket s) { return s!=null && AUDIO_READY.containsKey(s); }
    static boolean acceptsAudioReady(JSONObject ok) {
        Object v=ok.opt("audioReady");
        return "ok".equals(ok.optString("t")) && (Integer.valueOf(1).equals(v)||Long.valueOf(1L).equals(v));
    }

    public static void send(OutputStream out, JSONObject data) throws IOException {
        byte[] bytes=data.toString().getBytes(StandardCharsets.UTF_8);
        if (bytes.length>FRAME_LIMIT) throw new IOException("Oversized frame");
        byte[] line=Arrays.copyOf(bytes,bytes.length+1); line[bytes.length]='\n';
        out.write(line); out.flush();
    }
    public static final class Refused extends IOException {
        public Refused() { super("Authentication refused"); }
    }
    static String[] secureProtocols(SSLSocket socket){
        List<String> protocols=Arrays.asList(socket.getSupportedProtocols());
        return protocols.contains("TLSv1.3")?new String[]{"TLSv1.3","TLSv1.2"}:new String[]{"TLSv1.2"};
    }
    static SSLSocket openPinned(Peer peer,int port) throws GeneralSecurityException,IOException {
        return openPinned(peer,port,null);
    }
    static SSLSocket openPinned(final Peer peer,int port,java.util.function.Consumer<SSLSocket> ready) throws GeneralSecurityException,IOException {
        if(port!=PORT && port!=AUDIO_PORT) throw new IllegalArgumentException("Unknown paired service");
        SSLContext tls = SSLContext.getInstance("TLS");
        tls.init(null,new TrustManager[]{new X509TrustManager(){
            public X509Certificate[] getAcceptedIssuers(){return new X509Certificate[0];}
            public void checkClientTrusted(X509Certificate[] chain, String auth) throws CertificateException {
                throw new CertificateException("Not a server");
            }
            public void checkServerTrusted(X509Certificate[] chain, String auth) throws CertificateException {
                if (chain==null || chain.length==0) throw new CertificateException("No server certificate");
                try {
                    String actual=hex(MessageDigest.getInstance("SHA-256").digest(chain[0].getEncoded()));
                    if (!actual.equals(peer.pin)) throw new CertificateException("Incorrect certificate");
                    chain[0].checkValidity();
                } catch (NoSuchAlgorithmException e) { throw new CertificateException(e); }
            }
        }},null);
        SSLSocket socket=null;
        Socket tunnel=null;
        boolean verified=false;
        try {
            if(peer.relay()) {
                tunnel=peer.operator.bridge(port,ready);
                socket=(SSLSocket)tls.getSocketFactory().createSocket(tunnel,"clipbridge-peer.invalid",port,true);
            } else socket=(SSLSocket)tls.getSocketFactory().createSocket();
            if(ready!=null) ready.accept(socket);
            socket.setEnabledProtocols(secureProtocols(socket));
            if(!peer.relay()) socket.connect(new InetSocketAddress(InetAddress.getByAddress(peer.ip),port),6000);
            socket.setSoTimeout(8000); socket.setTcpNoDelay(true);
            socket.startHandshake();
            verified=true;
            return socket;
        } finally {
            if(!verified) try { if(socket!=null)socket.close();else if(tunnel!=null)tunnel.close(); }
            catch(IOException ignored){}
        }
    }

    public static SSLSocket connect(final Peer peer) throws GeneralSecurityException, IOException, JSONException {
        return connect(peer,"Android 手机");
    }
    public static SSLSocket connect(final Peer peer,String localName) throws GeneralSecurityException,IOException,JSONException {
        return connect(peer,localName,null);
    }
    static SSLSocket connect(final Peer peer,String localName,PhoneProof identity) throws GeneralSecurityException,IOException,JSONException {
        return connect(peer,localName,identity,null,null,null);
    }
    static SSLSocket connect(final Peer peer,String localName,PhoneProof identity,PhoneProof device,
                java.util.function.Consumer<String> approval,java.util.function.Consumer<SSLSocket> opening)
                throws GeneralSecurityException,IOException,JSONException {
        SSLSocket socket=openPinned(peer,PORT,opening);
        boolean verified=false;
        try {
            JSONObject hello=new JSONObject().put("t","hello").put("key",peer.key).put("fileV",2)
                .put("audioReady",1).put("audioAuto",1).put("name",safeName(localName,"Android 手机"));
            if(peer.mode()==Mode.LAN) hello.put("fileLarge",1);
            if(identity!=null) hello.put("fileTrust",1);
            if(device!=null) hello.put("deviceV",1);
            send(socket.getOutputStream(),hello);
            JSONObject ack=read(socket.getInputStream());
            if(device!=null && "device_challenge".equals(ack.optString("t"))) {
                if(!integer(ack.opt("deviceV"),1) || !peer.mode().name().equals(ack.opt("deviceRoute"))) throw new Refused();
                JSONObject proof=new JSONObject().put("t","device_identity");
                String own;
                try { own=device.sign(peer.pin,ack.getString("deviceNonce"),proof); }
                catch(Exception unavailable) {throw new GeneralSecurityException("Cannot verify device");}
                if(integer(ack.opt("deviceReview"),1)){
                    if(approval!=null)approval.accept(own);
                    socket.setSoTimeout(100000);
                }
                send(socket.getOutputStream(),proof);
                ack=read(socket.getInputStream());
                String audioKey=ack.optString("deviceAudio","");
                if(!"ok".equals(ack.optString("t")) || !integer(ack.opt("deviceV"),1) ||
                    !audioKey.matches("[A-Za-z0-9_-]{43}"))throw new Refused();
                AUDIO_SESSION.put(socket,audioKey);
            }
            if (!"ok".equals(ack.optString("t"))) throw new Refused();
            FILE_CAPS.put(socket,negotiatedFiles(peer.mode(),ack));
            if(identity!=null && fileV2(socket) && integer(ack.opt("fileTrust"),1)) {
                JSONObject proof=new JSONObject().put("t","file_identity");
                String ownPin=null;
                try { ownPin=identity.sign(peer.pin,ack.getString("fileNonce"),proof); }
                catch(Exception unavailable) {
                    // No reusable key on this phone: preserve the manual transfer path.
                    proof=new JSONObject().put("t","file_identity");
                }
                send(socket.getOutputStream(),proof);
                if(ownPin!=null) FILE_PROOFS.put(socket,ownPin);
            }
            if(acceptsAudioReady(ack)) AUDIO_READY.put(socket,true);
            if(integer(ack.opt("audioAuto"),1)) AUDIO_AUTO.put(socket,true);
            Object name=ack.opt("name");
            if(name instanceof String) DEVICE_NAMES.put(socket,safeName((String)name,"Windows 电脑"));
            socket.setSoTimeout(55000);
            verified=true;
            return socket;
        } finally {
            if (!verified) try { socket.close(); } catch (IOException ignored) {}
        }
    }
}
