package app.clipbridge.update;

import java.io.*;
import java.net.URI;
import java.net.Proxy;
import java.net.SocketException;
import java.net.SocketTimeoutException;
import java.net.UnknownHostException;
import java.util.Locale;
import javax.net.ssl.SSLException;
import java.net.CookieHandler;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.*;
import java.security.interfaces.ECPublicKey;
import java.security.spec.*;
import java.util.Base64;
import java.util.regex.Pattern;
import javax.net.ssl.HttpsURLConnection;

/** Java 8 language + Android API 26 compatible core. Never invokes an installer. */
public final class ClipBridgeUpdate {
    public static final int MAX_MANIFEST=2048, MAX_BUILD=2100000000;
    private static final Pattern DEC=Pattern.compile("[1-9][0-9]{0,11}");
    private static final Pattern VERSION=Pattern.compile("(0|[1-9][0-9]{0,3})[.](0|[1-9][0-9]{0,3})[.](0|[1-9][0-9]{0,3})");
    private static final Pattern PREFIX=Pattern.compile("/[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}/?");
    private static final String WINDOWS="windows-x64", ANDROID="android";
    private ClipBridgeUpdate(){}
    public static final class Floor {
        public final long build;
        private final byte[] hash;
        public Floor(long b,byte[] h) {
            if(b<0||b>MAX_BUILD||h==null||h.length!=32) throw new IllegalArgumentException("Rollback policy");
            build=b;hash=h.clone();
        }
    }
    /** Only successful signature verification can construct this value. */
    public static final class Manifest {
        public final String target, version;
        public final long build, published, expires, size;
        private final byte[] hash,keyID;
        private Manifest(String t,String v,long[] n,byte[] h,byte[] k) {
            target=t;version=v;build=n[0];published=n[1];expires=n[2];size=n[3];hash=h.clone();keyID=k.clone();
        }
        public Floor floor(){return new Floor(build,hash);}
        public String hashHex(){return hex(hash);}
        public String artifactPath(){return "/releases/stable/"+build+"/"+(ANDROID.equals(target)?"ClipBridge-Android.apk":"ClipBridge-Windows-x64.exe");}
    }
    private static long cap(String t){
        return WINDOWS.equals(t)?128L<<20:ANDROID.equals(t)?64L<<20:0;
    }
    private static String hex(byte[] input){
        char[] out=new char[input.length*2];
        String h="0123456789abcdef";
        for(int i=0;i<input.length;i++){
            out[i*2]=h.charAt((input[i]&255)>>>4);
            out[i*2+1]=h.charAt(input[i]&15);
        }
        return new String(out);
    }
    public static byte[] unhex(String s)throws IOException{
        if(!s.matches("[a-f0-9]{64}")) throw new IOException("Invalid digest");
        byte[] out=new byte[32];
        for (int i=0;i<out.length;i++)out[i]=(byte)Integer.parseInt(s.substring(2*i,2*i+2),16);
        return out;
    }
    private static ECPublicKey checkKey(PublicKey key)throws GeneralSecurityException{
        if(!(key instanceof ECPublicKey)) throw new InvalidKeyException("Expected release P-256 key");
        ECPublicKey k=(ECPublicKey)key;
        AlgorithmParameters params=AlgorithmParameters.getInstance("EC");
        params.init(new ECGenParameterSpec("secp256r1"));
        ECParameterSpec actual=k.getParams(),want=params.getParameterSpec(ECParameterSpec.class);
        if(!actual.getCurve().equals(want.getCurve())||!actual.getOrder().equals(want.getOrder())||
           !actual.getGenerator().equals(want.getGenerator())||actual.getCofactor()!=want.getCofactor())
            throw new InvalidKeyException("Expected release P-256 key");
        return k;
    }
    public static ECPublicKey parsePublicPem(byte[] raw)throws GeneralSecurityException{
        String s=new String(raw,StandardCharsets.US_ASCII).trim();
        String begin="-----BEGIN PUBLIC KEY-----", end="-----END PUBLIC KEY-----";
        if(!s.startsWith(begin)||!s.endsWith(end)) throw new InvalidKeyException("Expected SPKI public key");
        byte[] encoded;
        try {encoded=Base64.getDecoder().decode(s.substring(begin.length(),s.length()-end.length()).replaceAll("[\r\n ]",""));}
        catch(IllegalArgumentException e){throw new InvalidKeyException("Bad public key",e);}
        return checkKey(KeyFactory.getInstance("EC").generatePublic(new X509EncodedKeySpec(encoded)));
    }
    public static Manifest verify(byte[] raw,PublicKey key,String target,long installed,Floor floor,long unix)
            throws GeneralSecurityException,IOException {
        if(raw.length==0||raw.length>MAX_MANIFEST||floor==null||installed<0||installed>MAX_BUILD)throw new IOException("Invalid manifest");
        for(byte c:raw) if(c!='\n'&&(c<32||c>126)) throw new IOException("Invalid manifest encoding");
        String[] parts=new String(raw,StandardCharsets.US_ASCII).split("\n",-1);
        if(parts.length!=12||!"CBU1".equals(parts[0])||!"product=clipbridge".equals(parts[1])||
            !"track=stable".equals(parts[2])||!parts[11].isEmpty())throw new IOException("Invalid manifest shape");
        String[] labels={"target=","version=","build=","published=","expires=","size=","sha256=","sig="};
        String[] v=new String[labels.length];
        for(int i=0;i<labels.length;i++){
            if(!parts[i+3].startsWith(labels[i]))throw new IOException("Invalid field order");
            v[i]=parts[i+3].substring(labels[i].length());
        }
        if(cap(v[0])==0||!VERSION.matcher(v[1]).matches())throw new IOException("Invalid artifact identity");
        long[] n=new long[4];
        for(int i=0;i<n.length;i++){
            if(!DEC.matcher(v[i+2]).matches())throw new IOException("Invalid numeric metadata");
            n[i]=Long.parseLong(v[i+2]);
        }
        if(n[0]>MAX_BUILD||n[3]>cap(v[0])||n[2]<=n[1]||n[2]-n[1]>14L*86400)
            throw new IOException("Metadata outside configured limits");
        byte[] hash=unhex(v[6]),sig;
        try {sig=Base64.getUrlDecoder().decode(v[7]);}
        catch(IllegalArgumentException e){throw new IOException("Invalid signature encoding");}
        if(sig.length<8||sig.length>72||!v[7].equals(Base64.getUrlEncoder().withoutPadding().encodeToString(sig)))
            throw new IOException("Invalid signature encoding");
        Signature verifier=Signature.getInstance("SHA256withECDSA");
        verifier.initVerify(checkKey(key));
        verifier.update(raw,0,raw.length-parts[10].length()-1);
        if(!verifier.verify(sig)) throw new SignatureException("Unknown release signature");
        if(!v[0].equals(target))throw new IOException("Artifact is for a different platform");
        if(n[2]<=unix||n[1]>unix+300)throw new IOException("Manifest expired or system time incorrect");
        if(n[0]<installed||n[0]<floor.build||(n[0]==floor.build&&!MessageDigest.isEqual(hash,floor.hash)))throw new IOException("Older or conflicting build");
        if(n[0]==installed)throw new IOException("Already on this build");
        return new Manifest(v[0],v[1],n,hash,MessageDigest.getInstance("SHA-256").digest(key.getEncoded()));
    }
    public static void verifyArtifact(InputStream input,Manifest m)throws GeneralSecurityException,IOException{
        copyArtifact(input,null,m,0);
    }
    private static void checkInterrupted()throws InterruptedIOException {
        if(Thread.currentThread().isInterrupted())throw new InterruptedIOException("Update operation canceled");
    }
    private static void copyArtifact(InputStream input,OutputStream out,Manifest m,long deadline)
            throws GeneralSecurityException,IOException {
        MessageDigest d=MessageDigest.getInstance("SHA-256");
        byte[] buf=new byte[32768];long n=0;
        while(n<=m.size){
            checkInterrupted();
            if(deadline!=0&&System.nanoTime()-deadline>=0)throw new IOException("Download took too long");
            int read=input.read(buf,0,(int)Math.min(buf.length,m.size+1-n));
            if(read<0)break;
            if(read==0)throw new IOException("Invalid empty read");
            n+=read;
            if(n>m.size)throw new IOException("Signed size exceeded");
            d.update(buf,0,read);
            if(out!=null)out.write(buf,0,read);
        }
        checkInterrupted();
        if(n!=m.size||!MessageDigest.isEqual(m.hash,d.digest()))throw new IOException("Signed length or SHA-256 mismatch");
    }

    public static final String OFFICIAL="official", MIRROR="mirror";

    // Only these errors permit retrying an alternate endpoint. In particular
    // proof failures, 3xx, 401/403, cancellations, and TLS/certificate
    // errors are never translated into this type.
    public static final class TransportFailure extends IOException {
        TransportFailure(String message, Throwable cause){super(message,cause);}
    }
    private static boolean statusUnavailable(int code) {
        switch(code) {
            case 408: case 404: case 410: case 429: case 500: case 502: case 503: case 504:return true;
            default:return false;
        }
    }
    private static IOException classifyAvailability(IOException e) {
        if(e instanceof TransportFailure||Thread.currentThread().isInterrupted())return e;
        for(Throwable c=e;c!=null;c=c.getCause()){
            if(c instanceof SSLException||c instanceof java.security.cert.CertificateException)return e;
            if(c.getCause()==c)break;
        }
        if(e instanceof SocketException||e instanceof SocketTimeoutException||e instanceof UnknownHostException||
            e instanceof EOFException)return new TransportFailure("Release source unreachable",e);
        return e;
    }
    private static String publicationBase(String base) throws IOException {
        URI u;
        try{u=URI.create(base);}catch(IllegalArgumentException e){throw new IOException("Invalid release source");}
        if(!"https".equals(u.getScheme())||u.getHost()==null||u.getRawUserInfo()!=null||
           u.getRawQuery()!=null||u.getRawFragment()!=null) throw new IOException("Invalid HTTPS release source");
        String p=u.getRawPath();
        if(p==null||(!p.isEmpty()&&!"/".equals(p)&&!PREFIX.matcher(p).matches()))throw new IOException("Invalid release path prefix");
        return base.endsWith("/")?base.substring(0,base.length()-1):base;
    }
    /** Empty means not configured. Require a public-shaped DNS hostname, no IPs, non-443 ports, or local labels. */
    public static String normalizeMirror(String raw)throws IOException{
        if(raw==null||raw.trim().isEmpty())return "";
        String base=publicationBase(raw.trim());
        URI u=URI.create(base);
        String host=u.getHost().toLowerCase(Locale.ROOT);
        String[] parts=host.split("[.]",-1);
        int port=u.getPort();
        String authority=u.getRawAuthority().toLowerCase(Locale.ROOT);
        if(!authority.equals(host)&&!authority.equals(host+":443"))throw new IOException("Invalid mirror authority");
        if(base.length()>384||host.length()>253||parts.length<2||(port!=-1&&port!=443))
            throw new IOException("Mirror needs a public HTTPS hostname");
        String tld=parts[parts.length-1];
        if(!tld.matches("[a-z]{2,63}")||tld.matches("local|localhost|internal|test|invalid|example|lan|home|localdomain|arpa|onion|corp"))
            throw new IOException("Mirror needs a public HTTPS hostname");
        for(String part:parts)if(!part.matches("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"))
            throw new IOException("Invalid mirror hostname");
        return "https://"+host+u.getRawPath();
    }
    static final String PRESET_OFFICIAL="https://2495108914y-beep.github.io/ClipBridge";
    private static final String PRESET_RAW="https://raw.githubusercontent.com/2495108914y-beep/ClipBridge/main/docs";
    private static final String PRESET_PROXY="https://gh-proxy.org/"+PRESET_RAW;
    public static final class MirrorPreset {
        public final String id,label,base;
        public final boolean thirdParty;
        private MirrorPreset(String id,String label,String base,boolean thirdParty) {
            this.id=id;this.label=label;this.base=base;this.thirdParty=thirdParty;
        }
    }
    private static final MirrorPreset[] PRESETS={
        new MirrorPreset("gh-proxy-org","GH-Proxy.org（第三方加速）",PRESET_PROXY,true),
        new MirrorPreset("github-raw","GitHub Raw（官方备用）",PRESET_RAW,false)
    };
    /** Offline prefill list. Does not select a mirror or start a request. */
    public static MirrorPreset[] mirrorPresets(){ return PRESETS.clone(); }
    private static MirrorPreset lookupPreset(String raw) {
        if(raw==null)return null;
        String key=raw.trim();
        if(key.endsWith("/"))key=key.substring(0,key.length()-1);
        for(MirrorPreset p:PRESETS)if(p.base.equals(key))return p;
        return null;
    }
    public static String normalizeMirrorChoice(String raw)throws IOException {
        MirrorPreset p=lookupPreset(raw);
        return p==null?normalizeMirror(raw):p.base;
    }
    public static final class Candidate {
        public final Manifest manifest;
        public final String source;
        private final RoutedSource owner;
        private Candidate(Manifest m,String s,RoutedSource o){manifest=m;source=s;owner=o;}
    }
    public static final class Staged {
        public final File file;
        public final String source;
        private Staged(File f,String s){file=f;source=s;}
    }
    public static final class RoutedSource {
        private final Source official,mirror;
        public RoutedSource(String officialBase,String mirrorBase,String target,PublicKey key,boolean preferMirror)
                throws GeneralSecurityException,IOException {
            official=new Source(officialBase,target,key);
            if(!preferMirror){mirror=null;return;}
            MirrorPreset preset=lookupPreset(mirrorBase);
            if(preset!=null){
                if(!PRESET_OFFICIAL.equals(official.base))throw new IOException("Preset is only for the published ClipBridge project");
                mirror=new Source(preset.base,target,key,preset);
                return;
            }
            String alt=normalizeMirror(mirrorBase);
            if(alt.isEmpty()||alt.equalsIgnoreCase(official.base))throw new IOException("Mirror must be configured separately");
            String normalizedOfficial="";
            try{normalizedOfficial=normalizeMirror(official.base);}catch(IOException ignored){/* Already valid as official. */}
            if(alt.equalsIgnoreCase(normalizedOfficial))throw new IOException("Mirror must be configured separately");
            mirror=new Source(alt,target,key);
        }
        Source selectedMirror() { return mirror; }
        // Test injection: loopback only uses separately constructed TLS sources.
        RoutedSource(Source official,Source mirror){this.official=official;this.mirror=mirror;}
        public Candidate check(long installed,Floor floor,long unix)throws GeneralSecurityException,IOException{
            if(mirror==null)return new Candidate(official.check(installed,floor,unix),OFFICIAL,this);
            try {return new Candidate(mirror.check(installed,floor,unix),MIRROR,this);}
            catch(TransportFailure e) {
                checkInterrupted();
                try {return new Candidate(official.check(installed,floor,unix),OFFICIAL,this);}
                catch(TransportFailure second){throw new TransportFailure("Mirror and official release source are unavailable",second);}
            }
        }
        public Staged stage(Candidate c,File cacheDir)throws GeneralSecurityException,IOException{
            if(c==null||c.owner!=this)throw new IOException("Candidate belongs to a different update check");
            if(OFFICIAL.equals(c.source))return new Staged(official.stage(c.manifest,cacheDir),OFFICIAL);
            try {return new Staged(mirror.stage(c.manifest,cacheDir),MIRROR);}
            catch(TransportFailure e) {
                checkInterrupted();
                // No re-fetch or trust change: the signed manifest still
                // names the exact build, artifact length and expected digest.
                try {return new Staged(official.stage(c.manifest,cacheDir),OFFICIAL);}
                catch(TransportFailure second){throw new TransportFailure("Mirror and official release source are unavailable",second);}
            }
        }
    }
    public static final class Source {
        private final String base,target;
        private final ECPublicKey pinnedKey;
        /** The HTTPS base (optionally one fixed project prefix) and release key are application constants. */
        public Source(String base,String target,PublicKey releaseKey)throws GeneralSecurityException,IOException{
            this(base,target,releaseKey,null);
        }
        private Source(String base,String target,PublicKey releaseKey,MirrorPreset preset)
                throws GeneralSecurityException,IOException {
            if(cap(target)==0)throw new IOException("Invalid update platform");
            if(preset!=null&&(!base.equals(preset.base)||preset!=lookupPreset(base)))
                throw new IOException("Unknown mirror preset");
            this.base=preset==null?publicationBase(base):preset.base;
            this.target=target;this.pinnedKey=checkKey(releaseKey);
        }
        URL resourceURL(String relative)throws IOException {
            if(!relative.equals("/updates/stable/"+target+".cbu")){
                String prefix="/releases/stable/";
                if(!relative.startsWith(prefix))throw new IOException("Unexpected update resource");
                String[] args=relative.substring(prefix.length()).split("/",-1);
                String filename=ANDROID.equals(target)?"ClipBridge-Android.apk":"ClipBridge-Windows-x64.exe";
                if(args.length!=2||!DEC.matcher(args[0]).matches()||Long.parseLong(args[0])>MAX_BUILD||!args[1].equals(filename))
                    throw new IOException("Unexpected update resource");
            }
            return new URL(base+relative);
        }
        private HttpsURLConnection open(String path)throws IOException{
            checkInterrupted();
            // ClipBridge has no shared login/browser session. Fail closed
            // rather than letting a process-wide cookie handler attach cookies.
            if(CookieHandler.getDefault()!=null)throw new IOException("Unexpected cookie handler in update client");
            HttpsURLConnection c=(HttpsURLConnection)resourceURL(path).openConnection(Proxy.NO_PROXY);
            c.setInstanceFollowRedirects(false);
            c.setConnectTimeout(8000);c.setReadTimeout(12000);c.setUseCaches(false);
            c.setRequestProperty("Accept-Encoding","identity");
            try {
                int code=c.getResponseCode();
                checkInterrupted();
                String encoding=c.getContentEncoding();
                if(statusUnavailable(code))throw new TransportFailure("Release file unavailable (HTTP "+code+")",null);
                if(code!=200||(encoding!=null&&!encoding.equalsIgnoreCase("identity")))
                    throw new IOException("Release source rejected ("+code+")");
                return c;
            }catch(IOException e){c.disconnect();throw classifyAvailability(e);}
        }
        public Manifest check(long installed,Floor floor,long unix)throws GeneralSecurityException,IOException {
            HttpsURLConnection c=open("/updates/stable/"+target+".cbu");
            long deadline=System.nanoTime()+30_000_000_000L;
            try(InputStream in=c.getInputStream();ByteArrayOutputStream out=new ByteArrayOutputStream()){
                for(;;){
                    checkInterrupted();
                    if(System.nanoTime()-deadline>=0)throw new IOException("Metadata timed out");
                    int b=in.read();if(b<0)break;
                    if(out.size()==MAX_MANIFEST)throw new IOException("Metadata too large");
                    out.write(b);
                }
                checkInterrupted();
                return verify(out.toByteArray(),pinnedKey,target,installed,floor,unix);
            } finally{c.disconnect();}
        }
        /** cacheDir must be the app's private cache directory. Only returns a verified candidate. */
        public File stage(Manifest m,File cacheDir)throws GeneralSecurityException,IOException{
            if(!target.equals(m.target)||!MessageDigest.isEqual(m.keyID,MessageDigest.getInstance("SHA-256").digest(pinnedKey.getEncoded())))
                throw new IOException("Update not signed for current release identity");
            if(m.expires<=System.currentTimeMillis()/1000L) throw new IOException("Manifest expired before download");
            long deadline=System.nanoTime()+180_000_000_000L;
            HttpsURLConnection c=open(m.artifactPath());
            File tmp=null;
            boolean keep=false;
            try{
                long len=c.getContentLengthLong();
                if(len>=0&&len!=m.size)throw new IOException("Signed size mismatch");
                tmp=File.createTempFile(".clipbridge-update-",".verified",cacheDir);
                // The private directory is the mandatory boundary; these
                // owner-only file permissions are defense in depth.
                tmp.setReadable(false,false);tmp.setReadable(true,true);
                tmp.setWritable(false,false);tmp.setWritable(true,true);
                tmp.setExecutable(false,false);
                try(InputStream in=c.getInputStream();FileOutputStream out=new FileOutputStream(tmp)){
                    copyArtifact(in,out,m,deadline);out.getFD().sync();
                }
                checkInterrupted();
                keep=true;return tmp;
            }finally{
                if(tmp!=null&&!keep)tmp.delete();
                c.disconnect();
            }
        }
    }
}
