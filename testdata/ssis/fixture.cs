using System; using Microsoft.SqlServer.Dts.Runtime;
class M { static void Main(){
 var app=new Application();
 using(var p=Project.CreateProject(@"C:\src\ssisprobe\out.ispac")){
  p.Name="gosmo_fixture"; p.Description="A fixture for the live tests"; p.ProtectionLevel=DTSProtectionLevel.DontSaveSensitive;
  var a=p.Parameters.Add("Region",TypeCode.String); a.Value="EU"; a.Description="Region to load";
  var b=p.Parameters.Add("ApiKey",TypeCode.String); b.Sensitive=true; b.Description="A sensitive parameter";
  var c=p.Parameters.Add("Batch",TypeCode.Int32); c.Value=100; 
  var d=p.Parameters.Add("Since",TypeCode.DateTime); d.Value=new DateTime(2026,1,2,3,4,5);
  var e=p.Parameters.Add("Full",TypeCode.Boolean); e.Value=false;
  foreach(var n in new[]{"Wait","Fail"}){
   var k=new Package(); k.Name=n; k.ProtectionLevel=DTSProtectionLevel.DontSaveSensitive; k.CreatorName="gosmo"; k.CreatorComputerName="GOSMO"; k.CreationDate=new DateTime(2026,1,1);
   if(n=="Wait"){ k.Description="Waits, then succeeds";
    var s=k.Parameters.Add("Seconds",TypeCode.Int32); s.Value=2; s.Description="How long to wait";
    var cm=k.Connections.Add("OLEDB"); cm.Name="Target"; cm.ConnectionString="Data Source=.;Initial Catalog=tempdb;Provider=MSOLEDBSQL;Integrated Security=SSPI;";
    Task(k,"First","/c exit 0",null);
    Task(k,"Pause","/c ping -n 3 127.0.0.1","\"/c ping -n \" + (DT_WSTR, 10)(@[$Package::Seconds] + 1) + \" 127.0.0.1\"");
    k.PrecedenceConstraints.Add(k.Executables[0],k.Executables[1]);
   } else { var x=k.Parameters.Add("ExitCode",TypeCode.Int32); x.Required=true; x.Description="The exit code to fail with";
    Task(k,"Exit nonzero","/c exit 1",null); }
   p.PackageItems.Add(k,n+".dtsx"); p.PackageItems[n+".dtsx"].EntryPoint=true;
  }
  p.Save();
 } Console.WriteLine("ok"); }
 static void Task(Package k,string name,string args,string expr){
  var t=(TaskHost)k.Executables.Add("STOCK:ExecuteProcessTask"); t.Name=name; t.Description="Execute Process Task";
  t.Properties["Executable"].SetValue(t,@"C:\Windows\System32\cmd.exe"); t.Properties["Arguments"].SetValue(t,args); t.Properties["RequireFullFileName"].SetValue(t,false);
  if(expr!=null) t.SetExpression("Arguments",expr);
 }}
